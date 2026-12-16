package model

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

func TestJigStatusPaletteStack(t *testing.T) {
	t.Setenv("JIG_HOST_STATE", "/unavailable")
	u := newHostThemeTestUI(t, nil)
	u.state, u.focus = uiChat, uiFocusEditor
	u.EnableLocalJig()
	u.textarea.SetValue("chat draft")
	u.openJig("/jig")
	p := &u.jig
	status := jigStatus{ID: strings.Repeat("a", 32), Revision: 3, Prompt: &jigPrompt{ID: "same", Kind: "question", Text: "Which?"}}
	u.receiveJig(jigResult{seq: p.seq, status: status})
	p.input.SetValue("answer draft")
	for _, chooseStatus := range []bool{false, true} {
		u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
		if front := u.dialog.DialogLast(); front == nil || front.ID() != dialog.CommandsID || !u.dialog.ContainsDialog(p.ID()) {
			t.Fatal("palette not stacked above status")
		}
		u.receiveJig(jigResult{seq: p.seq, status: status})
		if u.dialog.DialogLast().ID() != dialog.CommandsID {
			t.Fatal("background update took focus")
		}
		if chooseStatus {
			for _, r := range "jig status" {
				u.handleKeyPressMsg(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
			u.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
		} else {
			u.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
		}
		if u.dialog.DialogLast() != p || p.input.Value() != "answer draft" || p.busy {
			t.Fatalf("lost prompt or changed workflow: %v", p.mode)
		}
	}
	u.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
	if u.dialog.HasDialogs() || u.textarea.Value() != "chat draft" {
		t.Fatal("duplicate dialog or lost chat draft")
	}
}

func TestJigStatusPendingNavigationReadOnly(t *testing.T) {
	p := testJig(t, "rose-pine")
	a, b, c := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	p.sessions = []jigEntry{{ID: a, Pending: true}, {ID: b, Status: "completed"}, {ID: c, Status: "pending_confirmation"}}
	p.status = jigStatus{ID: a, Prompt: &jigPrompt{ID: "answer", Kind: "question"}}
	p.setMode("answer")
	p.input.SetValue("draft")
	jump := tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModCtrl}
	if _, ok := p.HandleMsg(jump).(dialog.ActionCmd); !ok || p.busy || p.loaded || p.status.ID != c || p.input.Value() != "" {
		t.Fatal("did not select next pending run")
	}
	p.receive(jigResult{seq: p.seq, status: jigStatus{ID: c, Pending: []string{"verify"}, Operations: []string{"retry", "confirm"}}, sessions: p.sessions})
	p.HandleMsg(jump)
	if p.status.ID != a || p.busy {
		t.Fatal("did not wrap")
	}
	p.receive(jigResult{seq: p.seq, status: jigStatus{ID: a, Prompt: &jigPrompt{ID: "answer", Kind: "question"}}, sessions: p.sessions})
	if p.input.Value() != "draft" {
		t.Fatal("lost answer draft")
	}
	p.sessions = p.sessions[:2]
	if p.HandleMsg(jump) != nil || p.busy || p.input.Value() != "draft" {
		t.Fatal("unnecessary reload or side effect")
	}
	p.choice = 2
	p.HandleMsg(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if p.choice != 0 {
		t.Fatal("unconfirmed choice retained")
	}
}
