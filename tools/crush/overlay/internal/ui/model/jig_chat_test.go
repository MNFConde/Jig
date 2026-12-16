package model

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/attachments"
)

func jigEditorFixture(t *testing.T) *UI {
	t.Helper()
	t.Setenv("JIG_HOST_STATE", "/unavailable")
	u := newTestUI()
	u.com.Workspace = jigWorkspace{}
	u.attachments = attachments.New(nil, attachments.Keymap{})
	u.EnableLocalJig()
	u.openJig("/jig select")
	c := u.jig.catalog
	u.dialog.CloseDialog(c.ID())
	c.selections[""] = jigDefinition{Version: "sha256:abcdef123456"}
	u.jig.route("")
	u.jig.bindChat("original")
	u.session = &session.Session{ID: "original"}
	return u
}
func TestJigEditorOwnership(t *testing.T) {
	u := jigEditorFixture(t)
	p := &u.jig
	r := p.route("original")
	if _, ok := u.submitJig("clarify"); ok || p.selected() == "" {
		t.Fatal("default chat intercepted")
	}
	u.cycleJig()
	if _, ok := u.submitJig("/jig status"); ok {
		t.Fatal("slash intercepted")
	}
	u.textarea.SetValue("task")
	if _, ok := u.submitJig("task"); !ok || !p.busy {
		t.Fatal("start not submitted")
	}
	id := strings.Repeat("a", 32)
	d := &jigDelivery{route: r, start: true, chat: "original", draft: "task"}
	u.session = &session.Session{ID: "other"}
	u.receiveJig(jigResult{seq: p.seq, delivery: d, accepted: true, acceptedID: id, write: true, status: jigStatus{ID: id}})
	if u.canCycleJig() || u.textarea.Value() != "task" || p.selected() != "" || u.jigEditorLine(120) != "" {
		t.Fatal("late response changed another chat")
	}
	if _, ok := u.submitJig("other chat"); ok {
		t.Fatal("other chat intercepted")
	}
	u.session = &session.Session{ID: "original"}
	if r.target != id || len(r.runs) != 1 {
		t.Fatal(r)
	}
	u.textarea.Reset()
	u.receiveJig(jigResult{seq: p.seq, status: jigStatus{ID: id, Status: "completed"}})
	if r.target != "" || len(r.runs) > 0 {
		t.Fatal("completed binding retained")
	}
}
func TestJigEditorRejectsStaleDraft(t *testing.T) {
	u := jigEditorFixture(t)
	p := &u.jig
	r := p.route("original")
	id := strings.Repeat("a", 32)
	r.target = id
	r.runs = []string{id}
	p.status = jigStatus{ID: id, Prompt: &jigPrompt{ID: "old", Kind: "question"}}
	u.textarea.SetValue("answer")
	u.receiveJig(jigResult{seq: p.seq, status: jigStatus{ID: id, Prompt: &jigPrompt{ID: "new", Kind: "question"}}})
	if cmd, ok := u.submitJig("answer"); !ok || cmd != nil || p.busy || !r.blocked {
		t.Fatal("stale reply sent")
	}
	if u.decideJig(jigDecision{"original", id, "old", "allow"}) != nil {
		t.Fatal("stale approval sent")
	}
	u.cycleJig()
	u.cycleJig()
	if r.target != jigStart {
		t.Fatal(r)
	}
	cmd, ok := u.submitJig("answer")
	if !ok || cmd == nil {
		t.Fatal("no command")
	}
	v := cmd().(jigResult)
	u.receiveJig(v)
	if !r.blocked || u.textarea.Value() != "answer" || v.accepted {
		t.Fatal("failure lost draft")
	}
	if cmd, ok := u.submitJig("answer"); !ok || cmd != nil {
		t.Fatal("unknown write retried")
	}
}
