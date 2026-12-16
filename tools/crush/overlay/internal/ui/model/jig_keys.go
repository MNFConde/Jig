package model

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

func (p *jigPanel) field() bool {
	return p.mode == "start" || p.mode == "answer" || p.mode == "confirm"
}
func (p *jigPanel) draftKey() string {
	if p.mode == "start" {
		return "start"
	}
	return p.mode + p.status.ID + p.status.promptID() + p.status.Checkpoint
}
func (p *jigPanel) setMode(mode string) {
	if p.field() {
		if v := p.input.Value(); v != "" {
			p.drafts[p.draftKey()] = v
		} else {
			delete(p.drafts, p.draftKey())
		}
	}
	p.choice = 0
	p.mode = mode
	p.input.Reset()
	if p.field() {
		p.input.SetValue(p.drafts[p.draftKey()])
		p.input.CursorEnd()
	}
}
func (s jigStatus) can(op string) bool { return slices.Contains(s.Operations, op) }
func (p *jigPanel) options() []string {
	switch p.mode {
	case "cancel":
		return []string{"Keep running", "Cancel run"}
	case "retry":
		return []string{"Go back", "Retry once"}
	case "":
		if p.status.Prompt != nil && p.status.Prompt.Kind == "approval" {
			return []string{"Deny", "Allow once"}
		}
	}
	return nil
}
func (p *jigPanel) HandleMsg(msg tea.Msg) dialog.Action {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		if key.Matches(k, dialog.CloseKey) {
			return dialog.ActionClose{}
		}
		if k.String() == "ctrl+p" && !p.approvalOnly {
			p.choice = 0
			return dialog.ActionOpenDialog{DialogID: dialog.CommandsID}
		}
		if p.busy {
			return nil
		}
		switch k.String() {
		case "up":
			p.offset = max(0, p.offset-1)
			return nil
		case "down":
			p.offset++
			return nil
		case "ctrl+r":
			p.notice = ""
			return dialog.ActionCmd{Cmd: p.refresh(p.status.ID)}
		}
		if p.fault != "" || !p.loaded {
			return nil
		}
		switch k.String() {
		case "ctrl+d":
			if !p.field() {
				p.typed = !p.typed
				p.offset = 0
				return nil
			}
		case "ctrl+o":
			p.folded = !p.folded
			p.offset = 0
			return nil
		case "ctrl+n":
			p.notice = ""
			p.typed = false
			p.setMode("start")
			p.offset = 0
			return nil
		case "ctrl+x":
			if p.status.can("cancel") && p.mode != "start" {
				p.setMode("cancel")
			}
			return nil
		case "tab", "shift+tab":
			if len(p.options()) > 0 {
				p.moveChoice(k.String() != "shift+tab")
				return nil
			}
			return p.switchRun(k.String() == "tab")
		case "ctrl+down":
			if id := p.nextPending(); id != "" {
				return p.selectRun(id)
			}
			return nil
		case "ctrl+right", "ctrl+left":
			return p.switchRun(k.String() == "ctrl+right")
		case "left", "right":
			if len(p.options()) > 0 {
				p.moveChoice(k.String() == "right")
				return nil
			}
		case "enter":
			return p.activate()
		case "r":
			if p.mode == "" && p.status.can("retry") {
				p.setMode("retry")
				return nil
			}
		case "c":
			if p.mode == "" && p.status.can("confirm") {
				p.setMode("confirm")
				return nil
			}
		}
	}
	if p.field() && !p.busy && p.fault == "" {
		var cmd tea.Cmd
		p.input, cmd = p.input.Update(msg)
		return dialog.ActionCmd{Cmd: cmd}
	}
	return nil
}
func (p *jigPanel) moveChoice(next bool) {
	if p.choice == 0 {
		p.choice = 1
		if next {
			p.choice = 2
		}
	} else {
		p.choice = 3 - p.choice
	}
}
func (p *jigPanel) switchRun(next bool) dialog.Action {
	if len(p.sessions) == 0 {
		return nil
	}
	i := slices.IndexFunc(p.sessions, func(e jigEntry) bool { return e.ID == p.status.ID })
	if next {
		i++
	} else {
		i += len(p.sessions) - 1
	}
	return p.selectRun(p.sessions[i%len(p.sessions)].ID)
}

func (p *jigPanel) nextPending() string {
	current := slices.IndexFunc(p.sessions, func(e jigEntry) bool { return e.ID == p.status.ID })
	for offset := range p.sessions {
		e := p.sessions[(current+1+offset)%len(p.sessions)]
		if e.ID != p.status.ID && (e.Pending || e.Status == "pending_confirmation") {
			return e.ID
		}
	}
	return ""
}

func (p *jigPanel) selectRun(id string) dialog.Action {
	p.setMode("")
	p.notice, p.typed, p.offset = "", false, 0
	p.loaded = false
	p.status = jigStatus{ID: id}
	return dialog.ActionCmd{Cmd: p.refresh(id)}
}
func (p *jigPanel) activate() dialog.Action {
	s := p.status
	r := jigRequest{op: p.mode, id: s.ID, checkpoint: s.Checkpoint, revision: s.Revision, prompt: s.promptID()}
	if r.op == "start" {
		r.id = ""
	}
	if p.field() {
		r.arg = strings.TrimSpace(p.input.Value())
		if r.arg == "" {
			return nil
		}
	} else if len(p.options()) > 0 {
		if p.choice == 0 {
			return nil
		}
		if p.mode == "" {
			r.op, r.arg = "answer", "deny"
			if p.choice == 2 {
				r.arg = "allow"
			}
		} else if p.choice == 1 {
			p.setMode("")
			if s.Prompt != nil && s.Prompt.Kind == "question" {
				p.setMode("answer")
			}
			return nil
		}
	} else if s.can("continue") {
		r.op = "continue"
	} else if s.can("resume") {
		r.op = "resume"
	} else {
		return nil
	}
	if r.op == "retry" || r.op == "confirm" {
		if len(s.Pending) == 0 || !s.can(r.op) {
			return nil
		}
		r.action = s.Pending[0]
	}
	p.notice, p.typed, p.choice = "", false, 0
	return dialog.ActionCmd{Cmd: p.run(r)}
}
func (p *jigPanel) ShortHelp() []key.Binding {
	var keys []key.Binding
	add := func(k, label string) { keys = append(keys, key.NewBinding(key.WithKeys(k), key.WithHelp(k, label))) }
	switch {
	case p.fault != "":
		add("ctrl+r", "refresh")
	case p.field():
		add("enter", p.mode)
	case len(p.options()) > 0:
		add("←/→", "choose")
		add("enter", "confirm")
	case p.status.can("continue"):
		add("enter", "continue")
	case p.status.can("resume"):
		add("enter", "resume")
	case p.status.can("retry"):
		add("r", "retry")
		add("c", "confirm result")
	}
	keys = append(keys, dialog.CloseKey)
	if p.approvalOnly {
		return append(keys, key.NewBinding(key.WithKeys("↑/↓"), key.WithHelp("↑/↓", "scroll")))
	}
	add("ctrl+p", "commands")
	if p.nextPending() != "" {
		add("ctrl+↓", "pending")
	}
	if len(p.sessions) > 1 || p.mode == "start" && len(p.sessions) > 0 {
		if len(p.options()) > 0 {
			add("ctrl+→", "switch")
		} else {
			add("tab", "switch")
		}
	}
	if p.status.can("cancel") && p.mode != "start" {
		add("ctrl+x", "cancel")
	}
	if p.mode != "start" {
		add("ctrl+n", "new")
	}
	if p.status.Step > 1 {
		add("ctrl+o", "fold")
	}
	if !p.field() {
		add("ctrl+d", "details")
	}
	add("↑/↓", "scroll")
	return keys
}
func (p *jigPanel) FullHelp() [][]key.Binding { return [][]key.Binding{p.ShortHelp()} }
