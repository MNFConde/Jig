//go:build linux || darwin

package host

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jig/workflow"
)

type questioning struct{ editor }

func (f *questioning) Run(ctx context.Context, ws, sid, run, prompt string) (string, error) {
	if strings.HasPrefix(prompt, "NODE=work") && !strings.Contains(prompt, `"answer":"yes please"`) {
		return `{"jig_clarification":"Fix it?"}`, nil
	}
	return f.editor.Run(ctx, ws, sid, run, prompt)
}

func awaitPrompt(t *testing.T, h *Host, id, kind string) string {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		s := send(t, h, "/v1/sessions/"+id+"?workspace_id="+h.id, nil, 200)
		if p, ok := s["prompt"].(map[string]any); ok && p["kind"] == kind {
			if s["node"] != "work" || s["step"] != float64(1) {
				t.Fatal(s)
			}
			return p["prompt_id"].(string)
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("missing " + kind)
	return ""
}

func answerCode(h *Host, id, prompt, answer string) int {
	data, _ := json.Marshal(map[string]string{"workspace_id": h.id, "prompt_id": prompt, "answer": answer})
	w := httptest.NewRecorder()
	h.handler().ServeHTTP(w, httptest.NewRequest("POST", "/v1/sessions/"+id+"/answer", strings.NewReader(string(data))))
	return w.Code
}

func TestInteractionIsolation(t *testing.T) {
	dir, state := privateRoot(t), privateRoot(t)
	path := filepath.Join(dir, "calc.py")
	if err := os.WriteFile(path, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../examples/quickstart.json")
	if err != nil {
		t.Fatal(err)
	}
	client := &questioning{}
	connect := func() remote { return client }
	edit := editPolicy{"calc.py", "work"}
	h, err := openMode(t.Context(), dir, state, data, nil, connect, edit, true)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	start := func(key string) string {
		q := startRequest(h)
		q.ID = key
		return send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	}
	a, b := start("a"), start("b")
	pa, pb := awaitPrompt(t, h, a, "question"), awaitPrompt(t, h, b, "question")
	if answerCode(h, a, pb, "yes please") != 409 || answerCode(h, b, pa, "yes please") != 409 {
		t.Fatal("foreign answer")
	}
	codes := make(chan int, 2)
	for range 2 {
		go func() { codes <- answerCode(h, a, pa, "yes please") }()
	}
	if x, y := <-codes, <-codes; x+y != 202+409 || x != 202 && y != 202 {
		t.Fatal(x, y)
	}
	p := awaitPrompt(t, h, a, "approval")
	if answerCode(h, a, p, "always") != 400 || answerCode(h, a, p, "deny") != 202 || answerCode(h, a, p, "allow") != 409 {
		t.Fatal("denial")
	}
	waitState(t, h, a, "pending_confirmation")
	if s, e := os.ReadFile(path); e != nil || string(s) != "bad" {
		t.Fatal("denial wrote file")
	}
	if answerCode(h, b, pb, "yes please") != 202 {
		t.Fatal("other session lost")
	}
	p = awaitPrompt(t, h, b, "approval")
	if answerCode(h, b, p, "allow") != 202 {
		t.Fatal("approval")
	}
	waitState(t, h, b, "paused")
	if s, e := os.ReadFile(path); e != nil || string(s) != "fixed" {
		t.Fatal("missing edit")
	}
	c := start("c")
	pc := awaitPrompt(t, h, c, "question")
	s, err := h.service.Status(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	send(t, h, "/v1/sessions/"+c+"/cancel", &request{ID: "cancel-c", Workspace: h.id, Checkpoint: s.CheckpointID}, 202)
	if answerCode(h, c, pc, "yes") != 409 {
		t.Fatal("stale prompt")
	}
	waitState(t, h, c, "pending_confirmation")
}

func TestInteractiveCommand(t *testing.T) {
	h := launchFixture(t, privateRoot(t), privateRoot(t), &fixture{})
	defer h.Close()
	h.interactive = true
	exe, err := filepath.EvalSymlinks("/bin/echo")
	if err != nil {
		t.Fatal(err)
	}
	node := workflow.Node{ID: "test", Argv: []string{exe, "hello"}}
	h.allow = [][]string{node.Argv}
	for _, answer := range []string{"deny", "allow"} {
		h.jobs["one"] = &job{}
		done := make(chan error, 1)
		go func() {
			r, e := h.runApproved(t.Context(), h.dir, node, "one", 1)
			if e == nil && r.Stdout != "hello\n" {
				t.Error(r)
			}
			done <- e
		}()
		var p *prompt
		for deadline := time.Now().Add(time.Second); p == nil && time.Now().Before(deadline); {
			h.mu.Lock()
			p = h.jobs["one"].prompt
			h.mu.Unlock()
			time.Sleep(time.Millisecond)
		}
		if p == nil || !strings.Contains(p.Text, exe) || answerCode(h, "one", p.ID, answer) != 202 {
			t.Fatal(p)
		}
		if e := <-done; (e == nil) != (answer == "allow") {
			t.Fatal(e)
		}
	}
}

func TestInteractiveCommandWorkflow(t *testing.T) {
	data, err := os.ReadFile("../examples/two-step.json")
	if err != nil {
		t.Fatal(err)
	}
	var d workflow.Definition
	if err = json.Unmarshal(data, &d); err != nil {
		t.Fatal(err)
	}
	exe, err := filepath.EvalSymlinks("/bin/echo")
	if err != nil {
		t.Fatal(err)
	}
	argv := []string{exe, "verified"}
	for i, n := range d.Nodes {
		if n.Kind == workflow.KindCommand {
			d.Nodes[i].Argv = argv
		}
	}
	data, err = json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{}
	dir, state := privateRoot(t), privateRoot(t)
	connect := func() remote { return f }
	h, err := openMode(t.Context(), dir, state, data, [][]string{argv}, connect, editPolicy{}, true)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			h.Close()
		}
	}()
	q := startRequest(h)
	id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	path := "/v1/sessions/" + id + "?workspace_id=" + h.id
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		s := send(t, h, path, nil, 200)
		if p, ok := s["prompt"].(map[string]any); ok {
			if s["step"] != float64(1) || s["node"] != "test" || !strings.Contains(p["text"].(string), exe) {
				t.Fatal(s)
			}
			if answerCode(h, id, p["prompt_id"].(string), "allow") != 202 {
				t.Fatal("approval rejected")
			}
			waitState(t, h, id, "paused")
			if s = send(t, h, path, nil, 200); !strings.Contains(s["verification"].(string), "exit 0 verified") {
				t.Fatal(s)
			}
			if err = h.Close(); err != nil {
				t.Fatal(err)
			}
			closed = true
			if other, e := open(t.Context(), dir, state, data, [][]string{argv}, connect); e == nil {
				other.Close()
				t.Fatal("approval downgrade")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no command approval")
}

func TestCheckSummaryDoesNotPublishCommandSecrets(t *testing.T) {
	note := checkSummary(workflow.CommandResult{Stdout: "private-output", Stderr: "private-error"})
	if strings.Contains(note, "private") || !strings.Contains(note, "stdout 14 B") {
		t.Fatal("unsafe status summary")
	}
}
