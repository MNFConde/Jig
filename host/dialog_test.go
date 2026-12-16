//go:build linux || darwin

package host

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jig/workflow"
)

// Exercise the same control API as the editor. Only model calls are simulated:
// the database, workflow engine, approved echo and host restart are real.
func TestChatTwoDefinitionsAcrossRestart(t *testing.T) {
	dir, state := privateRoot(t), privateRoot(t)
	base, err := os.ReadFile("../examples/quickstart.json")
	if err != nil {
		t.Fatal(err)
	}
	exe, err := filepath.EvalSymlinks("/bin/echo")
	if err != nil {
		t.Fatal(err)
	}
	argv := []string{exe, "private-check-output"}
	f := &fixture{}
	launch := func() *Host {
		t.Helper()
		h, err := openMode(t.Context(), dir, state, base, [][]string{argv}, func() remote { return f }, editPolicy{}, true)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := launch()
	defer func() { h.Close() }()
	a, b := startRequest(h), startRequest(h)
	a.ID, a.Task, a.Selected = uuid.NewString(), "first", true
	b.ID, b.Task, b.Selected = uuid.NewString(), "second", true
	one := send(t, h, "/v1/start", &a, 202)["session_id"].(string)
	nextA := waitState(t, h, one, "paused")
	b.Workflow = publishDialogWorkflow(t, h, argv)
	two := send(t, h, "/v1/start", &b, 202)["session_id"].(string)
	approveDialogCheck(t, h, one, two, 1)
	nextB := waitState(t, h, two, "paused")
	nextB.ID = uuid.NewString()

	readTimeline(t, h, one, timelineBody(h, b.ID, 0), 403)
	readTimeline(t, h, two, timelineBody(h, a.ID, 0), 403)
	seen := make(map[string]bool)
	cursorA := checkDialogEvents(t, h, one, a.ID, 0, 1, false, seen)
	cursorB := checkDialogEvents(t, h, two, b.ID, 0, 1, true, seen)
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = launch()
	// Lost start acknowledgements must not fork additional instances.
	if send(t, h, "/v1/start", &b, 202)["session_id"] != two || send(t, h, "/v1/start", &a, 202)["session_id"] != one {
		t.Fatal("lost start identity")
	}
	send(t, h, "/v1/sessions/"+two+"/continue", &nextB, 202)
	send(t, h, "/v1/sessions/"+one+"/continue", &nextA, 202)
	waitState(t, h, one, "completed")
	approveDialogCheck(t, h, one, two, 2)
	waitState(t, h, two, "completed")
	checkDialogEvents(t, h, one, a.ID, cursorA, 2, false, seen)
	checkDialogEvents(t, h, two, b.ID, cursorB, 2, true, seen)
	for id, q := range map[string]request{one: a, two: b} {
		result := send(t, h, "/v1/sessions/"+id+"?workspace_id="+h.id, nil, 200)
		if result["workflow_version"] != q.Workflow || result["task"] != q.Task {
			t.Fatal("workflow drift", result)
		}
	}
}

func publishDialogWorkflow(t *testing.T, h *Host, argv []string) string {
	t.Helper()
	data, err := os.ReadFile("../examples/two-step.json")
	if err != nil {
		t.Fatal(err)
	}
	var d workflow.Definition
	if err := json.Unmarshal(data, &d); err != nil {
		t.Fatal(err)
	}
	for i, n := range d.Nodes {
		if n.Kind == workflow.KindCommand {
			d.Nodes[i].Argv = argv
		}
	}
	body, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.handler().ServeHTTP(w, httptest.NewRequest("POST", "/v1/workflows/publish?workspace_id="+h.id, bytes.NewReader(body)))
	var published struct {
		Version string `json:"workflow_version"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &published) != nil || published.Version == h.version || published.Version == "" {
		t.Fatal(w.Code, w.Body)
	}
	return published.Version
}

func approveDialogCheck(t *testing.T, h *Host, other, id string, step int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		status := send(t, h, "/v1/sessions/"+id+"?workspace_id="+h.id, nil, 200)
		if p, ok := status["prompt"].(map[string]any); ok {
			if p["kind"] != "approval" || status["node"] != "test" || status["step"] != float64(step) {
				t.Fatal(status)
			}
			pid := p["prompt_id"].(string)
			if answerCode(h, other, pid, "allow") != 409 {
				t.Fatal("cross-instance approval")
			}
			replies := make(chan int, 2)
			for range 2 {
				go func() { replies <- answerCode(h, id, pid, "allow") }()
			}
			x, y := <-replies, <-replies
			if !(x == 202 && y == 409 || x == 409 && y == 202) {
				t.Fatal(x, y)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("missing command approval")
}

func checkDialogEvents(t *testing.T, h *Host, id, receipt string, cursor int64, step int, command bool, seen map[string]bool) int64 {
	t.Helper()
	nodes := []string{"work"}
	if command {
		nodes = []string{"explore", "execute", "test", "review", "record", "progress"}
	}
	for {
		raw := readTimeline(t, h, id, timelineBody(h, receipt, cursor), 200)
		var page struct {
			Events []timelineEntry
			Cursor int64
			More   bool
		}
		if err := json.Unmarshal([]byte(raw), &page); err != nil || page.Cursor <= cursor || strings.Contains(raw, "private-check-output") {
			t.Fatal(raw, err)
		}
		for _, e := range page.Events {
			if len(nodes) == 0 || e.Node != nodes[0] || e.Step != step || e.Seq <= cursor || e.Seq > page.Cursor {
				t.Fatal(raw)
			}
			nodes = nodes[1:]
			if e.Node == "test" {
				if e.Kind != "command" || !strings.HasPrefix(e.Check, "exit 0 ") || e.ChildID != "" {
					t.Fatal("invalid check", e)
				}
			} else {
				if e.Kind != "agent" || e.ChildID == "" || seen[e.ChildID] || e.Reply != "private answer" {
					t.Fatal("invalid child", e)
				}
				seen[e.ChildID] = true
			}
		}
		cursor = page.Cursor
		if !page.More {
			break
		}
	}
	if len(nodes) != 0 {
		t.Fatal("missing nodes", nodes)
	}
	return cursor
}
