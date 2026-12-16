//go:build linux || darwin

package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jig/core"
	"jig/workflow"
)

func TestInterruptedHostDoesNotResubmit(t *testing.T) {
	dir, state := privateRoot(t), privateRoot(t)
	f := &fixture{started: make(chan string, 1)}
	h := launchFixture(t, dir, state, f)
	q := startRequest(h)
	id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	select {
	case <-f.started:
	case <-time.After(3 * time.Second):
		t.Fatal("no run")
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = launchFixture(t, dir, state, f)
	defer h.Close()
	s, err := h.service.Status(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/sessions/" + id + "/resume"
	if s.Status == "ready" {
		r := request{Workspace: h.id, ID: "recover", Checkpoint: s.CheckpointID}
		send(t, h, path, &r, 202)
	}
	pending := waitState(t, h, id, "pending_confirmation")
	if f.calls.Load() != 1 {
		t.Fatal("replayed after shutdown")
	}
	bad := pending
	bad.Result = json.RawMessage(`{}`)
	send(t, h, path, &bad, 409)
	bad.Result = json.RawMessage(`"result"`)
	bad.Retry = true
	send(t, h, path, &bad, 400)
	bad.Retry = false
	var stale int64
	bad.Revision = &stale
	send(t, h, path, &bad, 409)
}

func TestCommandPolicyAndPinnedResume(t *testing.T) {
	data, err := os.ReadFile("../examples/two-step.json")
	if err != nil {
		t.Fatal(err)
	}
	var d workflow.Definition
	if err = json.Unmarshal(data, &d); err != nil {
		t.Fatal(err)
	}
	exe, err := filepath.EvalSymlinks("/usr/bin/touch")
	if err != nil {
		t.Fatal(err)
	}
	argv := []string{exe, "verified"}
	for i := range d.Nodes {
		if d.Nodes[i].Kind == workflow.KindCommand {
			d.Nodes[i].Argv = argv
		}
	}
	data, err = json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	f := &fixture{}
	dir, state := privateRoot(t), privateRoot(t)
	connect := func() remote { return f }
	if _, err = open(ctx, dir, state, data, nil, connect); err != errDenied {
		t.Fatal(err)
	}
	h, err := open(ctx, dir, state, data, [][]string{argv}, connect)
	if err != nil {
		t.Fatal(err)
	}
	q := startRequest(h)
	id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	next := waitState(t, h, id, "paused")
	if _, err = os.Stat(filepath.Join(dir, "verified")); err != nil {
		t.Fatal(err)
	}
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}
	h = launchFixture(t, dir, state, f)
	defer h.Close()
	if h.version == q.Workflow {
		t.Fatal("workflow did not change")
	}
	prior := f.calls.Load()
	catalog := send(t, h, "/v1/workflows?workspace_id="+h.id, nil, 200)
	if len(catalog["workflows"].([]any)) != 1 {
		t.Fatal("revoked workflow still selectable")
	}
	q.ID, q.Selected = "revoked", true
	send(t, h, "/v1/start", &q, 409)
	send(t, h, "/v1/sessions/"+id+"/continue", &next, 503)
	if f.calls.Load() != prior {
		t.Fatal("resumed with revoked permission")
	}
}

func TestAdmissionRejectsInvalidControl(t *testing.T) {
	dir, state := privateRoot(t), privateRoot(t)
	f := &fixture{}
	h := launchFixture(t, dir, state, f)
	defer h.Close()
	q := startRequest(h)
	q.Workflow = "stale"
	send(t, h, "/v1/start", &q, 409)
	q.Workflow = h.version
	id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	next := waitState(t, h, id, "paused")
	path := "/v1/sessions/" + id + "/"
	send(t, h, path+"cancel", &next, 409)
	send(t, h, path+"other", &next, 400)
	send(t, h, path+"continue", &q, 400)
	send(t, h, "/v1/sessions/missing/resume", &next, 404)
	next.Checkpoint = "outdated"
	send(t, h, path+"continue", &next, 409)
	if _, err := open(t.Context(), dir, state, []byte("{}"), nil, nil); err == nil {
		t.Fatal("multiple hosts")
	}
	if _, err := open(t.Context(), dir, dir, []byte("{}"), nil, nil); err == nil {
		t.Fatal("state inside workspace")
	}
	if _, err := open(t.Context(), dir, filepath.Join(state, "missing"), nil, nil, nil); err == nil {
		t.Fatal("nonexistent state")
	}
	if _, err := h.agent(t.Context(), workflow.AgentInput{}); err != errBinding {
		t.Fatal(err)
	}
}

type generatedRemote struct {
	fixture
	valid bool
}

func (f *generatedRemote) Run(ctx context.Context, ws, sid, run, prompt string) (string, error) {
	if f.valid && strings.HasPrefix(prompt, "NODE=split\nSTEP=0") && strings.Contains(prompt, "Return only JSON") {
		return `{"steps":[{"id":"step-1","title":"Task"}]}`, nil
	}
	return "answer", nil
}

func TestGeneratedPlanNeedsVerifiedStructure(t *testing.T) {
	f := &generatedRemote{}
	h, err := open(t.Context(), privateRoot(t), privateRoot(t), core.DefaultWorkflow(), nil, func() remote { return f })
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := startRequest(h)
	id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	retry := waitState(t, h, id, "pending_confirmation")
	if retry.Action != "agent:0:split" {
		t.Fatal(retry)
	}
	bad := retry
	bad.Result = json.RawMessage(`"malformed"`)
	send(t, h, "/v1/sessions/"+id+"/resume", &bad, 409)
	f.valid = true
	retry.Retry = true
	send(t, h, "/v1/sessions/"+id+"/resume", &retry, 202)
	waitState(t, h, id, "completed")
}
