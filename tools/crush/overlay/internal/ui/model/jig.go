package model

import (
	"os"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/jigwire"
	"github.com/charmbracelet/crush/internal/ui/common"
)

type jigTick uint64
type jigResult struct {
	page            *jigPage
	delivery        *jigDelivery
	acceptedID      string
	seq             uint64
	sessions        []jigEntry
	status          jigStatus
	notice, fault   string
	write, accepted bool
}
type jigPanel struct {
	approvalOnly                       bool
	routes                             map[string]*jigRoute
	catalog                            *jigCatalog
	selected                           func() string
	com                                *common.Common
	local, busy, loaded, typed, folded bool
	seq                                uint64
	status                             jigStatus
	sessions                           []jigEntry
	notice, fault, mode                string
	input                              textinput.Model
	offset, choice                     int
	drafts                             map[string]string
}

func (m *UI) EnableLocalJig() { m.jig.local = true }
func jigConfigured() bool     { _, ok := os.LookupEnv("JIG_HOST_STATE"); return ok }
func (p *jigPanel) enabled(value string) bool {
	first, _ := word(value)
	return jigConfigured() && first == "/jig"
}
func (p *jigPanel) init(c *common.Common) {
	p.com = c
	p.routes = make(map[string]*jigRoute)
	p.input = textinput.New()
	p.input.SetStyles(c.Styles.TextInput)
	p.input.SetVirtualCursor(false)
	p.input.Focus()
	p.drafts = make(map[string]string)
}
func (p *jigPanel) ID() string { return "jig-workflow" }

func (m *UI) openJig(value string) tea.Cmd {
	p := &m.jig
	if p.com == nil {
		p.init(m.com)
	}
	if p.local && (value == "/jig define" || value == "/jig select") {
		return m.openCatalog(value == "/jig define")
	}
	if m.dialog.ContainsDialog(p.ID()) {
		m.dialog.BringToFront(p.ID())
		if value == "/jig" {
			return nil
		}
	} else {
		m.dialog.OpenDialog(p)
	}
	if p.busy {
		return nil
	}
	p.offset, p.choice, p.notice, p.typed = 0, 0, "", false
	p.setMode("")
	if !p.local {
		p.fault = "Jig requires a local Unix workspace"
		return nil
	}
	if value == "/jig" {
		// Make the field usable immediately while revalidating its prompt.
		if p.loaded && p.status.ID == "" {
			p.setMode("start")
		}
		if p.status.Prompt != nil && p.status.Prompt.Kind == "question" {
			p.setMode("answer")
		}
		return p.refresh(p.status.ID)
	}
	r, ok := parseJig(value)
	if !ok {
		p.notice = jigHelp
		return nil
	}
	p.typed = true
	if r.op == "status" {
		p.loaded = false
	}
	return p.run(r)
}

func (p *jigPanel) refresh(id string) tea.Cmd { return p.run(jigRequest{id: id}) }
func (p *jigPanel) run(r jigRequest) tea.Cmd {
	if p.busy || !p.local {
		return nil
	}
	if r.op == "start" && p.selected != nil {
		r.version = p.selected()
	}
	p.seq++
	p.busy = r.op != "" && r.op != "status"
	result := jigResult{delivery: r.delivery, seq: p.seq, write: p.busy}
	receipts := p.receipts()
	state, dir := os.Getenv("JIG_HOST_STATE"), p.com.Workspace.WorkingDir()
	return func() tea.Msg {
		c, err := jigwire.Connect(state, dir)
		if err != nil {
			result.fault = "Jig unavailable · " + err.Error()
			return result
		}
		id := r.id
		if result.write {
			id, err = r.post(c)
			if err != nil {
				result.notice = "Jig request failed · " + err.Error() + " · check status before retry"
				return result
			}
			result.accepted = true
			result.acceptedID = id
			result.notice = "✓ Accepted"
			if r.op == "start" {
				result.notice = "✓ Started"
			}
			if r.typed {
				result.notice = "Jig accepted " + id
				if r.op == "start" {
					result.notice = "Jig started " + id
				}
			}
		}
		var index struct{ Sessions []jigEntry }
		if err = c.Do("GET", "/v1/sessions?workspace_id="+c.WorkspaceID, nil, &index); err != nil {
			result.fault = "Jig unavailable · " + err.Error()
			return result
		}
		result.sessions = index.Sessions
		if id == "" && len(index.Sessions) > 0 {
			id = index.Sessions[0].ID
		}
		if id != "" {
			result.status, err = jigGet(c, id)
			if err != nil {
				result.fault = "Jig status failed · " + err.Error()
			}
		}
		if result.fault == "" {
			result.loadPage(receipts, c.WorkspaceID, c.Do)
		}
		return result
	}
}
func (p *jigPanel) receive(v jigResult) tea.Cmd {
	if v.seq != p.seq {
		return nil
	}
	p.busy = false
	p.fault = v.fault
	if v.notice != "" {
		p.notice = v.notice
	}
	if v.accepted {
		p.input.Reset()
		p.setMode("")
	}
	if v.fault != "" {
		p.choice = 0
	}
	if v.fault == "" && (!v.write || v.accepted) {
		old := p.status
		s := v.status
		changed := old.ID != s.ID || old.Checkpoint != s.Checkpoint || old.Revision != s.Revision || old.promptID() != s.promptID()
		if changed && p.mode != "start" {
			p.setMode("")
			p.offset, p.choice = 0, 0
		}
		p.sessions, p.status, p.loaded = v.sessions, s, true
		if p.mode == "" && s.ID == "" {
			p.setMode("start")
		}
		if p.mode == "" && s.Prompt != nil && s.Prompt.Kind == "question" {
			p.setMode("answer")
		}
	}
	delay := 2 * time.Second
	if p.status.Active || v.accepted {
		delay = 600 * time.Millisecond
	}
	if p.fault != "" {
		delay = 4 * time.Second
	}
	return tea.Tick(delay, func(time.Time) tea.Msg { return jigTick(v.seq) })
}
func (s jigStatus) promptID() string {
	if s.Prompt != nil {
		return s.Prompt.ID
	}
	return ""
}
