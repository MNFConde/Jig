package model

import (
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

// Freeze the displayed scope and prompt ID until the user makes a choice.
// The host arbitrates simultaneous answers from different clients.
type jigApproval struct {
	jigPanel
	chat string
}
type jigDecision struct{ chat, id, prompt, answer string }

func (a *jigApproval) ID() string { return "jig-approval" }
func (m *UI) openJigApproval(chat string, s jigStatus) {
	a := &jigApproval{chat: chat}
	a.init(m.com)
	a.status, a.loaded, a.approvalOnly = s, true, true
	m.dialog.OpenDialog(a)
}
func (a *jigApproval) HandleMsg(msg tea.Msg) dialog.Action {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	switch k.String() {
	case "esc":
		return dialog.ActionClose{}
	case "up", "down", "left", "right", "tab", "shift+tab":
		return a.jigPanel.HandleMsg(msg)
	case "enter":
		if a.choice == 0 {
			return nil
		}
		value := "deny"
		if a.choice == 2 {
			value = "allow"
		}
		return jigDecision{a.chat, a.status.ID, a.status.promptID(), value}
	}
	return nil
}
func (m *UI) decideJig(d jigDecision) tea.Cmd {
	p := &m.jig
	r := p.routes[d.chat]
	if m.currentSessionID() != d.chat || r == nil || r.target != d.id || p.status.ID != d.id || p.status.promptID() != d.prompt || p.fault != "" {
		return nil
	}
	return m.sendJig(r, "", jigRequest{op: "answer", id: d.id, prompt: d.prompt, arg: d.answer})
}
