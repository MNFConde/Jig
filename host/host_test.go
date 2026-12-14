//go:build linux || darwin

package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jig/core"
	"jig/workflow"
)

type fixture struct {
	calls     atomic.Int32
	started   chan string
	cancelled chan string
	fail      bool
}

func (f *fixture) Available(context.Context) bool                 { return true }
func (f *fixture) Inspect(context.Context, string, string) string { return "unlinked_message" }
func (f *fixture) Prepare(context.Context, string) (string, string, error) {
	return "workspace", fmt.Sprint(f.calls.Add(1)), nil
}
func (f *fixture) Run(ctx context.Context, ws, sid, run, prompt string) (string, error) {
	if !strings.HasPrefix(run, "jig-text-v1-") || ws != "workspace" {
		return "", errors.New("wrong run")
	}
	if sid == "1" && f.started != nil {
		f.started <- sid
		<-ctx.Done()
		return "", ctx.Err()
	}
	if sid == "1" && f.fail {
		return "", io.ErrUnexpectedEOF
	}
	return "private answer", nil
}
func (f *fixture) Cancel(ctx context.Context, ws, sid string) error { f.cancelled <- sid; return nil }

func launchFixture(t *testing.T, dir, state string, f *fixture) *Host {
	if err := os.Chmod(state, 0700); err != nil {
		t.Fatal(err)
	}
	t.Helper()
	data, err := os.ReadFile("../examples/quickstart.json")
	if err != nil {
		t.Fatal(err)
	}
	h, err := open(t.Context(), dir, state, data, nil, func() remote { return f })
	if err != nil {
		t.Fatal(err)
	}
	return h
}
func send(t *testing.T, h *Host, path string, q *request, status int) map[string]any {
	t.Helper()
	data, _ := json.Marshal(q)
	method := "POST"
	if q == nil {
		method = "GET"
	}
	w := httptest.NewRecorder()
	h.handler().ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(string(data))))
	if w.Code != status || strings.Contains(w.Body.String(), "private answer") {
		t.Fatalf("%s got %d want %d: %s", path, w.Code, status, w.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
func startRequest(h *Host) request {
	return request{Workspace: h.id, ID: "start", Task: "task", Workflow: h.version}
}
func waitState(t *testing.T, h *Host, id, status string) request {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		result := send(t, h, "/v1/sessions/"+id+"?workspace_id="+h.id, nil, 200)
		if result["active"] == false {
			if result["status"] != status {
				t.Fatalf("want %s got %v", status, result)
			}
			rev := int64(result["revision"].(float64))
			q := request{Workspace: h.id, ID: "next", Checkpoint: result["checkpoint_id"].(string)}
			if status == "pending_confirmation" {
				if result["observation"] != "unlinked_message" {
					t.Fatal(result)
				}
				q.Action = result["pending_actions"].([]any)[0].(string)
				q.Revision = &rev
			}
			return q
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("worker timeout")
	return request{}
}
func TestDurableRecovery(t *testing.T) {
	for _, retry := range []bool{false, true} {
		t.Run(fmt.Sprint(retry), func(t *testing.T) {
			dir, state := privateRoot(t), privateRoot(t)
			f := &fixture{fail: true}
			h := launchFixture(t, dir, state, f)
			start := startRequest(h)
			id := send(t, h, "/v1/start", &start, 202)["session_id"].(string)
			q := waitState(t, h, id, "pending_confirmation")
			if err := h.Close(); err != nil {
				t.Fatal(err)
			}
			if old, err := core.Open(t.Context(), filepath.Join(state, "sessions.db")); err == nil {
				old.Close()
				t.Fatal("legacy route accepted")
			}
			h = launchFixture(t, dir, state, f)
			defer h.Close()
			if send(t, h, "/v1/start", &start, 202)["session_id"] != id {
				t.Fatal("lost request")
			}
			start.Task = "changed"
			send(t, h, "/v1/start", &start, 409)
			path := "/v1/sessions/" + id + "/"
			plain := request{Workspace: h.id, Checkpoint: q.Checkpoint, ID: "plain"}
			send(t, h, path+"resume", &plain, 409)
			if f.calls.Load() != 1 {
				t.Fatal("replayed")
			}
			if retry {
				q.Retry = true
			} else {
				q.Result = json.RawMessage(`"verified"`)
			}
			send(t, h, path+"resume", &q, 202)
			send(t, h, path+"resume", &q, 202)
			next := waitState(t, h, id, "paused")
			var attempts, runs int
			if err := h.db.QueryRow("SELECT max(attempt),count(distinct run_id) FROM host_attempts WHERE action=?", q.Action).Scan(&attempts, &runs); err != nil {
				t.Fatal(err)
			}
			want := 1
			if retry {
				want = 2
			}
			if attempts != want || runs != want {
				t.Fatal(attempts, runs)
			}
			next.ID = "continue"
			send(t, h, path+"continue", &next, 202)
			waitState(t, h, id, "completed")
			if int(f.calls.Load()) != 4+want {
				t.Fatal(f.calls.Load())
			}
		})
	}
}

func TestBusyAndCancel(t *testing.T) {
	f := &fixture{started: make(chan string, 1), cancelled: make(chan string, 1)}
	h := launchFixture(t, privateRoot(t), privateRoot(t), f)
	defer h.Close()
	q := startRequest(h)
	id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	select {
	case <-f.started:
	case <-time.After(3 * time.Second):
		t.Fatal("no dispatch")
	}
	s, err := h.service.Status(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/sessions/" + id + "/"
	next := request{Workspace: h.id, Checkpoint: s.CheckpointID, ID: "cancel"}
	send(t, h, path+"resume", &next, 409)
	send(t, h, path+"cancel", &next, 202)
	select {
	case sid := <-f.cancelled:
		if sid != "1" {
			t.Fatal(sid)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel lost")
	}
	waitState(t, h, id, "pending_confirmation")
}

func TestBindingAndProtocol(t *testing.T) {
	dir, state := privateRoot(t), privateRoot(t)
	h := launchFixture(t, dir, state, &fixture{})
	if send(t, h, "/v1/host", nil, 200)["workspace_id"] != h.id {
		t.Fatal("wrong binding")
	}
	send(t, h, "/v2/host", nil, 426)
	send(t, h, "/v1/unknown", nil, 400)
	send(t, h, "/v1/sessions/x?workspace_id="+h.id, nil, 404)
	send(t, h, "/v1/sessions/x", nil, 403)
	q := startRequest(h)
	q.Workspace = "other"
	send(t, h, "/v1/start", &q, 403)
	send(t, h, "/v1/start", &request{}, 400)
	if _, err := lockState(state); err == nil {
		t.Fatal("second owner")
	}
	t.Cleanup(func() { os.RemoveAll(dir + ".old") })
	if err := os.Rename(dir, dir+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	send(t, h, "/v1/host", nil, 403)
	h.Close()
	data, _ := os.ReadFile("../examples/quickstart.json")
	if _, err := open(t.Context(), dir, state, data, nil, nil); err == nil {
		t.Fatal("workspace changed")
	}
}

func TestPermissionIntersection(t *testing.T) {
	dir := privateRoot(t)
	exe, err := filepath.EvalSymlinks("/usr/bin/env")
	if err != nil {
		t.Fatal(err)
	}
	key, _ := identity(dir)
	p := policy{dir: dir, binding: key}
	if err = os.Symlink(t.TempDir(), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, argv := range [][]string{{exe}, {"env"}, {exe, "../out"}, {exe, "--file=/etc/passwd"}, {exe, "link/file"}, {exe, "a/../b"}} {
		if p.allowed(argv) {
			t.Fatal("allowed by default")
		}
		if len(argv) > 1 || argv[0] != exe {
			p.allow = append(p.allow, argv)
			if p.allowed(argv) {
				t.Fatal(argv)
			}
		}
	}
	p.allow = [][]string{{exe}}
	t.Setenv("JIG_HOST_SECRET", "must-not-leak")
	node := workflow.Node{Kind: workflow.KindCommand, Argv: []string{exe}}
	result, err := p.execute(t.Context(), dir, node)
	if err != nil || result.ExitCode != 0 || strings.Contains(result.Stdout, "must-not-leak") {
		t.Fatal(result, err)
	}
	node.Argv = append(node.Argv, "unapproved")
	if p.validate(workflow.Definition{Nodes: []workflow.Node{node}}) == nil {
		t.Fatal("argument drift")
	}
	if _, err = p.execute(t.Context(), dir, node); err == nil {
		t.Fatal("executed denied command")
	}
}

func TestRewindInitialCheckpointDoesNotReusePlan(t *testing.T) {
	f := &fixture{}
	h := launchFixture(t, privateRoot(t), privateRoot(t), f)
	defer h.Close()
	ctx := t.Context()
	s, err := h.service.Create(ctx, h.dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err = h.service.Append(ctx, s.ID, s.Revision, "task")
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.launch(s)
	h.mu.Unlock()
	q := waitState(t, h, s.ID, "paused")
	current, err := h.service.Status(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.CheckpointID != q.Checkpoint {
		t.Fatal("checkpoint changed")
	}
	before := f.calls.Load()
	back, err := h.service.Rewind(ctx, s.ID, current.Revision, s.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	resume := request{ID: "resume", Workspace: h.id, Checkpoint: back.CheckpointID}
	send(t, h, "/v1/sessions/"+s.ID+"/resume", &resume, 202)
	h.wg.Wait()
	after, err := h.service.Status(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != "pending_confirmation" {
		t.Fatalf("unexpected replay: %s", after.Status)
	}
	failure, err := h.service.Failure(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range failure.Actions {
		if a.HasResult && strings.HasPrefix(a.Key, "agent:") {
			t.Fatalf("future result retained for %s", a.Key)
		}
	}
	if f.calls.Load() != before {
		t.Fatal("dispatched without authorization")
	}
}
