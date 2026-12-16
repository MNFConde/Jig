//go:build linux || darwin

package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jig/workflow"
)

type trackedChild struct {
	fixture
	dispatched chan string
	release    chan error
}

func (f *trackedChild) Run(ctx context.Context, _, _, run, prompt string) (string, error) {
	if !strings.HasPrefix(prompt, "NODE=work\n") {
		return "model planning", nil
	}
	select {
	case f.dispatched <- run:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	select {
	case err := <-f.release:
		return "checked outcome", err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestChatChildAttemptAndRecovery(t *testing.T) {
	data, err := os.ReadFile("../examples/quickstart.json")
	if err != nil {
		t.Fatal(err)
	}
	f := &trackedChild{dispatched: make(chan string), release: make(chan error, 1)}
	h, err := openMode(t.Context(), privateRoot(t), privateRoot(t), data, nil, func() remote { return f }, editPolicy{}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := startRequest(h)
	q.ID, q.Selected = uuid.NewString(), true
	id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	path := "/v1/sessions/" + id
	live := func() string {
		t.Helper()
		select {
		case run := <-f.dispatched:
			state := send(t, h, path+"?workspace_id="+h.id, nil, 200)
			c, ok := state["active_child"].(map[string]any)
			if !ok || c["node"] != "work" || c["task"] != "Inspect" || c["step"] != float64(1) || c["child_id"] == run || c["reply"] != nil {
				t.Fatalf("missing isolated active child: %v", state)
			}
			if got := readTimeline(t, h, id, timelineBody(h, q.ID, 0), 200); strings.Contains(got, run) || strings.Contains(got, "checked outcome") {
				t.Fatal("uncommitted reply", got)
			}
			return c["child_id"].(string)
		case <-time.After(5 * time.Second):
			t.Fatal("no child started")
		}
		return ""
	}
	first := live()
	f.release <- errors.New("private worker failure")
	retry := waitState(t, h, id, "pending_confirmation")
	if s := send(t, h, path+"?workspace_id="+h.id, nil, 200); s["active_child"] != nil {
		t.Fatal("child left active", s)
	}
	raw := readTimeline(t, h, id, timelineBody(h, q.ID, 0), 200)
	if !strings.Contains(raw, "pending_confirmation") || strings.Contains(raw, "private") || strings.Contains(raw, "checked outcome") {
		t.Fatal(raw)
	}
	retry.Retry = true
	send(t, h, path+"/resume", &retry, 202)
	second := live()
	if first == second || len(first) != 32 || len(second) != 32 {
		t.Fatal("retry reused attempt", first, second)
	}
	f.release <- nil
	waitState(t, h, id, "paused")
	last := readTimeline(t, h, id, timelineBody(h, q.ID, 0), 200)
	if strings.Count(last, second) != 1 || strings.Contains(last, first) || !strings.Contains(last, "checked outcome") {
		t.Fatal(last)
	}
	var page struct {
		Events []struct {
			Child string `json:"child_id"`
			Kind  string
		}
	}
	if err := json.Unmarshal([]byte(last), &page); err != nil || len(page.Events) != 2 || page.Events[1].Child != second || page.Events[1].Kind != "agent" {
		t.Fatal(last, err)
	}
}

func TestChatChildApprovedFileWithOptionalReply(t *testing.T) {
	for _, withReview := range []bool{false, true} {
		name := "file-only"
		if withReview {
			name = "file-and-reply"
		}
		t.Run(name, func(t *testing.T) {
			dir := privateRoot(t)
			path := filepath.Join(dir, "calc.py")
			if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile("../examples/quickstart.json")
			if err != nil {
				t.Fatal(err)
			}
			var d workflow.Definition
			if err = json.Unmarshal(data, &d); err != nil {
				t.Fatal(err)
			}
			d.Steps = []string{"Inspect"}
			if withReview {
				d.Nodes = append(d.Nodes, workflow.Node{ID: "review", Kind: workflow.KindAgent, Prompt: "Review the approved result."})
				for i := range d.Edges {
					if d.Edges[i].From == "work" {
						d.Edges[i].To = "review"
					}
				}
				d.Edges = append(d.Edges, workflow.Edge{From: "review", To: "step_end", When: workflow.WhenNext})
			}
			data, err = json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			client := &questioning{}
			h, err := openMode(t.Context(), dir, privateRoot(t), data, nil, func() remote { return client }, editPolicy{"calc.py", "work"}, true)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			q := startRequest(h)
			q.ID, q.Selected = uuid.NewString(), true
			id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
			question := awaitPrompt(t, h, id, "question")
			if answerCode(h, id, question, "yes please") != 202 || answerCode(h, id, question, "duplicate") != 409 {
				t.Fatal("question not single-use")
			}
			approve := awaitPrompt(t, h, id, "approval")
			before := readTimeline(t, h, id, timelineBody(h, q.ID, 0), 200)
			if strings.Contains(before, "calc.py") || strings.Contains(before, "fixed") {
				t.Fatal("premature artifact", before)
			}
			if answerCode(h, id, approve, "allow") != 202 || answerCode(h, id, approve, "allow") != 409 {
				t.Fatal("approval not single-use")
			}
			waitState(t, h, id, "completed")
			raw := readTimeline(t, h, id, timelineBody(h, q.ID, 0), 200)
			if strings.Contains(raw, "original") || strings.Contains(raw, "fixed") || strings.Contains(raw, "yes please") || !strings.Contains(raw, "calc.py") || strings.Contains(raw, "planned") != withReview {
				t.Fatal(raw)
			}
			actual, err := os.ReadFile(path)
			if err != nil || string(actual) != "fixed" {
				t.Fatal("wrong artifact", err)
			}
			var page struct{ Events []timelineEntry }
			if err := json.Unmarshal([]byte(raw), &page); err != nil || len(page.Events) == 0 {
				t.Fatal(err, raw)
			}
			edit := page.Events[0]
			var run string
			if err := h.db.QueryRow("SELECT run_id FROM host_attempts WHERE session_id=? AND action='agent:1:work' AND attempt=2", id).Scan(&run); err != nil || edit.ChildID != childID(run) || edit.Reply != "" {
				t.Fatal("wrong child after clarification", edit, err)
			}
			if withReview && (len(page.Events) != 2 || page.Events[1].ChildID == edit.ChildID) {
				t.Fatal("wrong review child", page)
			}
		})
	}
}

func TestChatChildMissingEvidenceAndReadErrors(t *testing.T) {
	h := launchFixture(t, privateRoot(t), privateRoot(t), &fixture{})
	defer h.Close()
	h.interactive = true
	q := startRequest(h)
	q.ID, q.Selected = uuid.NewString(), true
	id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	waitState(t, h, id, "paused")
	body := timelineBody(h, q.ID, 0)
	// A confirmed result may lack a recorded remote execution. Avoid
	// attributing such results to an agent invented by the presentation layer.
	if _, err := h.db.Exec("DELETE FROM host_attempts WHERE session_id=? AND action='agent:1:work'", id); err != nil {
		t.Fatal(err)
	}
	raw := readTimeline(t, h, id, body, 200)
	if strings.Contains(raw, "child_id") || !strings.Contains(raw, `"kind":"result"`) {
		t.Fatal(raw)
	}
	if _, err := h.db.Exec("ALTER TABLE host_attempts RENAME TO unavailable_attempts"); err != nil {
		t.Fatal(err)
	}
	readTimeline(t, h, id, body, 503)
	if err := h.service.Close(); err != nil {
		t.Fatal(err)
	}
	readTimeline(t, h, id, body, 503)
	if _, err := h.db.Exec("UPDATE events SET data=? WHERE session_id=? AND event_type='message'", []byte("{"), id); err != nil {
		t.Fatal(err)
	}
	readTimeline(t, h, id, body, 403)
}
