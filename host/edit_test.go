//go:build linux || darwin

package host

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jig/workflow"
)

type editor struct{ fixture }

func (*editor) Usage(context.Context, string, string) (int64, int64, bool) { return 11, 3, true }
func (*editor) Run(_ context.Context, _, _, _, prompt string) (string, error) {
	if !strings.Contains(prompt, "Current source") {
		return "", errDenied
	}
	if strings.HasPrefix(prompt, "NODE=work") {
		return `{"content":"fixed"}`, nil
	}
	return "planned", nil
}

func TestEditRestart(t *testing.T) {
	dir, state := privateRoot(t), privateRoot(t)
	path := filepath.Join(dir, "calc.py")
	if err := os.WriteFile(path, []byte("bad"), 0640); err != nil {
		t.Fatal(err)
	}
	// Set the exact starting mode even under a restrictive umask.
	if err := os.Chmod(path, 0640); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../examples/quickstart.json")
	if err != nil {
		t.Fatal(err)
	}
	client := &editor{}
	connect := func() remote { return client }
	edit := editPolicy{"calc.py", "work"}
	launch := func() *Host {
		h, err := openEdited(t.Context(), dir, state, data, nil, connect, edit)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := launch()
	q := startRequest(h)
	id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	next := waitState(t, h, id, "paused")
	s, err := readSource(path)
	if err != nil || string(s.data) != "fixed" || s.info.Mode().Perm() != 0640 {
		t.Fatal(s, err)
	}
	if u := h.usage(t.Context(), id); u == nil || *u != (usage{44, 12, 0}) {
		t.Fatal(u)
	}
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}
	if other, e := open(t.Context(), dir, state, data, nil, connect); e == nil {
		other.Close()
		t.Fatal("revoked binding reopened")
	}
	h = launch()
	defer h.Close()
	send(t, h, "/v1/sessions/"+id+"/continue", &next, 202)
	waitState(t, h, id, "completed")
	now, err := os.Stat(path)
	if err != nil || !os.SameFile(now, s.info) {
		t.Fatal("duplicate replacement")
	}
	if u := h.usage(t.Context(), id); u == nil || *u != (usage{55, 15, 0}) {
		t.Fatal(u)
	}
}

func TestEditApprovalShowsByteCountsAndBoundedPreviews(t *testing.T) {
	dir, state := privateRoot(t), privateRoot(t)
	path := filepath.Join(dir, "calc.py")
	before := strings.Repeat("a", 1024) + "do not include this tail"
	if err := os.WriteFile(path, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../examples/quickstart.json")
	if err != nil {
		t.Fatal(err)
	}
	client := &editor{}
	h, err := openMode(t.Context(), dir, state, data, nil, func() remote { return client }, editPolicy{"calc.py", "work"}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	start := startRequest(h)
	id := send(t, h, "/v1/start", &start, 202)["session_id"].(string)
	awaitPrompt(t, h, id, "approval")
	h.mu.Lock()
	text := h.jobs[id].prompt.Text
	h.mu.Unlock()
	if !strings.Contains(text, "Before: 1048 bytes") || !strings.Contains(text, "After: 5 bytes") ||
		!strings.Contains(text, strings.Repeat("a", 32)) || !strings.Contains(text, "fixed") {
		t.Fatalf("approval prompt omitted counts or previews: %q", text)
	}
	if strings.Contains(text, strings.Repeat("a", 257)) || strings.Contains(text, "do not include this tail") || len(text) > 1024 {
		t.Fatalf("approval preview was not bounded: %d bytes", len(text))
	}
}

func TestEditDenials(t *testing.T) {
	dir := privateRoot(t)
	path := filepath.Join(dir, "calc.py")
	d := workflow.Definition{Nodes: []workflow.Node{{ID: "work", Kind: workflow.KindAgent}}}
	for _, p := range []editPolicy{{"../calc.py", "work"}, {"calc.py", "wrong"}, {".env", "work"}, {"crush.json", "work"}, {"calc.py", "work"}} {
		if p.validate(dir, d) == nil {
			t.Fatal(p)
		}
	}
	for _, text := range []string{"", "null", "{}", `{"content":null}`, `{"content":"x","content":"y"}`, `{"content":"x","path":"other"}`, `{"content":" "}`, `{"content":"\u0000"}`, `{"content":"x"}{}`, `{"content":"` + strings.Repeat("a", sourceLimit+1) + `"}`} {
		if _, err := replacement(text); err == nil {
			t.Fatal("accepted invalid edit")
		}
	}
	for _, b := range [][]byte{{0xff}, {0}, make([]byte, sourceLimit+1), []byte("start")} {
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		if _, e := readSource(path); (e == nil) != validSource(b) {
			t.Fatal(e)
		}
	}
	binding, _ := identity(dir)
	h := Host{policy: policy{dir: dir, binding: binding}, edit: editPolicy{"calc.py", "work"}}
	s, _, err := h.sourcePrompt("work", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, e := h.apply(t.Context(), s, "bad"); e == nil {
		t.Fatal("invalid")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := h.apply(ctx, s, `{"content":"x"}`); e == nil {
		t.Fatal("cancel")
	}
	if err = os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := h.apply(t.Context(), s, `{"content":"x"}`); e == nil {
		t.Fatal("stale")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("../outside", path); err != nil {
		t.Fatal(err)
	}
	if _, _, e := h.sourcePrompt("work", ""); e == nil {
		t.Fatal("link")
	}
}

// Fail the journal write after the rename. Restart must require evidence
// from the operator even though Crush has already returned an answer.
func TestEditUnknownAfterRename(t *testing.T) {
	dir, state := privateRoot(t), privateRoot(t)
	path := filepath.Join(dir, "calc.py")
	if err := os.WriteFile(path, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../examples/quickstart.json")
	if err != nil {
		t.Fatal(err)
	}
	client := &editor{}
	launch := func() *Host {
		h, err := openEdited(t.Context(), dir, state, data, nil, func() remote { return client }, editPolicy{"calc.py", "work"})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := launch()
	if _, err = h.db.Exec(`CREATE TRIGGER lose_result BEFORE UPDATE OF has_result ON action_journal
 WHEN NEW.action_key='agent:1:work' AND NEW.has_result=1 BEGIN SELECT RAISE(ABORT,'lost result'); END`); err != nil {
		t.Fatal(err)
	}
	start := startRequest(h)
	id := send(t, h, "/v1/start", &start, 202)["session_id"].(string)
	q := waitState(t, h, id, "pending_confirmation")
	s, err := readSource(path)
	if err != nil || string(s.data) != "fixed" || q.Action != "agent:1:work" {
		t.Fatal(q, err)
	}
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}
	h = launch()
	defer h.Close()
	if _, err = h.db.Exec("DROP TRIGGER lose_result"); err != nil {
		t.Fatal(err)
	}
	send(t, h, "/v1/start", &start, 202)
	resume := "/v1/sessions/" + id + "/resume"
	send(t, h, resume, &request{Workspace: h.id, Checkpoint: q.Checkpoint, ID: "plain"}, 409)
	q.Result = []byte(`"verified source"`)
	send(t, h, resume, &q, 202)
	waitState(t, h, id, "paused")
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(current, s.info) || client.calls.Load() != 4 {
		t.Fatal("replayed edit", err)
	}
}
