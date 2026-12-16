package model

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/uuid"
)

// The status panel is workspace-wide. Only explicit editor starts add a
// destination to the originating chat, never a background status response.
type jigRoute struct {
	feeds        []*jigFeed
	blocked      bool
	runs         []string
	target, note string
}

const jigStart = "start"

type jigDelivery struct {
	startID     string
	chat, draft string
	route       *jigRoute
	start       bool
}

func (p *jigPanel) route(chat string) *jigRoute {
	if p.routes[chat] == nil {
		p.routes[chat] = &jigRoute{}
	}
	return p.routes[chat]
}
func (r *jigRoute) reset() { r.target, r.note, r.blocked = "", "", false }
func (p *jigPanel) bindChat(id string) {
	if p.catalog == nil {
		return
	}
	if item, ok := p.catalog.selections[""]; ok {
		p.catalog.selections[id] = item
		delete(p.catalog.selections, "")
	}
	if r := p.routes[""]; r != nil {
		p.routes[id] = r
		delete(p.routes, "")
	}
}
func (m *UI) canCycleJig() bool {
	p := &m.jig
	if !p.local || p.catalog == nil || m.bangMode {
		return false
	}
	r := p.routes[m.currentSessionID()]
	return p.selected() != "" || r != nil && (r.target != "" || len(r.runs) > 0)
}
func (m *UI) cycleJig() tea.Cmd {
	p := &m.jig
	if p.busy {
		return nil
	}
	r := p.route(m.currentSessionID())
	targets := []string{""}
	if p.selected() != "" {
		targets = append(targets, jigStart)
	}
	targets = append(targets, r.runs...)
	r.target = targets[(slices.Index(targets, r.target)+1)%len(targets)]
	r.note, r.blocked = "", false
	if validJigID(r.target) {
		return p.refresh(r.target)
	}
	return nil
}
func (m *UI) jigEditorLine(width int) string {
	if !m.canCycleJig() {
		return ""
	}
	p := &m.jig
	r := p.routes[m.currentSessionID()]
	label := "聊天"
	if r != nil {
		switch r.target {
		case "":
		case jigStart:
			label = "启动 " + shortVersion(p.selected()) + " · Enter 提交首步"
		default:
			label = shortVersion(r.target) + " · " + p.editorAction(r.target)
		}
		for _, f := range r.feeds {
			if f.unavailable {
				label += " · 结果待重连"
				break
			}
		}
		if r.blocked {
			label = r.note
		} else if r.note != "" {
			label += " · " + r.note
		}
	}
	return ansi.Truncate("Jig · Ctrl+Y 切换 · "+jigClean(label), max(1, width-2), "…")
}
func (p *jigPanel) editorAction(id string) string {
	s := p.status
	switch {
	case p.busy:
		return "提交中"
	case p.fault != "":
		return "离线 · Enter 刷新"
	case id != s.ID:
		return "Enter 加载实例"
	case s.Prompt != nil && s.Prompt.Kind == "question":
		return "回答 · " + s.Prompt.Text
	case s.Prompt != nil:
		return "空 Enter 查看审批"
	case s.can("continue"):
		return "Enter 继续"
	default:
		return s.summary() + " · " + s.Node
	}
}

// Intercept before Crush resets its editor. A bound draft must never fall
// through to ordinary chat when a write fails or its target disappears.
func (m *UI) submitJig(raw string) (tea.Cmd, bool) {
	p := &m.jig
	chat := m.currentSessionID()
	r := p.routes[chat]
	value := strings.TrimSpace(raw)
	if r == nil || r.target == "" || m.bangMode || p.enabled(value) {
		return nil, false
	}
	if p.busy || r.blocked {
		return nil, true
	}
	if len(m.attachments.List()) != 0 {
		return util.ReportWarn("Jig 仅接收文本，请先移除附件"), true
	}
	if r.target == jigStart {
		if value == "" || p.selected() == "" {
			return nil, true
		}
		cmd, err := m.ensureSession()
		if err != nil {
			return util.ReportError(err), true
		}
		if !m.hasSession() {
			return util.ReportWarn("未创建聊天，请重试"), true
		}
		return tea.Batch(cmd, m.sendJig(r, raw, jigRequest{op: "start", arg: value})), true
	}
	s := p.status
	if p.fault != "" || s.ID != r.target {
		return p.refresh(r.target), true
	}
	req := jigRequest{id: s.ID, checkpoint: s.Checkpoint}
	switch {
	case s.Prompt != nil && s.Prompt.Kind == "question" && value != "":
		req.op, req.prompt, req.arg = "answer", s.Prompt.ID, value
	case s.Prompt != nil && s.Prompt.Kind == "approval" && value == "":
		m.openJigApproval(chat, s)
		return nil, true
	case s.can("continue") && (value == "" || value == "继续" || strings.EqualFold(value, "continue")):
		req.op = "continue"
	default:
		return util.ReportWarn("Jig 未提交 · Ctrl+Y 切换输入目标"), true
	}
	return m.sendJig(r, raw, req), true
}
func (m *UI) sendJig(r *jigRoute, raw string, req jigRequest) tea.Cmd {
	r.note = ""
	req.delivery = &jigDelivery{chat: m.currentSessionID(), draft: raw, route: r, start: req.op == "start"}
	if req.delivery.start {
		req.delivery.startID = uuid.NewString()
	}
	return m.jig.run(req)
}

func (m *UI) receiveJig(v jigResult) tea.Cmd {
	p := &m.jig
	if v.seq != p.seq {
		return nil
	}
	if d := v.delivery; d != nil && d.start && v.accepted && slices.ContainsFunc(d.route.feeds, func(f *jigFeed) bool { return f.start == d.startID }) {
		return nil
	}
	old := p.status
	tick := p.receive(v)
	if d := v.delivery; d != nil {
		if !v.accepted {
			d.route.blocked = true
			d.route.note = "提交未确认，请先查看 Jig Status 并切换目标"
			return tick
		}
		if d.start {
			d.route.runs = append(d.route.runs, v.acceptedID)
			if d.route.target == jigStart {
				d.route.target = v.acceptedID
			}
		}
		if d.chat == m.currentSessionID() && d.draft != "" && m.textarea.Value() == d.draft {
			height := m.textarea.Height()
			m.textarea.Reset()
			m.handleTextareaHeightChange(height)
		}
	}
	m.updateJigFeed(v)
	// A peer may resolve this prompt while a local reply is still being typed.
	if r := p.routes[m.currentSessionID()]; r != nil && r.target == v.status.ID && validJigID(r.target) && m.textarea.Value() != "" && (v.status.Status == "completed" || old.ID == r.target && old.promptID() != "" && old.promptID() != v.status.promptID()) {
		r.blocked = true
		r.note = "目标已变化 · 草稿保留，请切换目标"
	}
	if v.status.Status == "completed" {
		for _, r := range p.routes {
			r.runs = slices.DeleteFunc(r.runs, func(id string) bool { return id == v.status.ID })
			if r.target == v.status.ID && !r.blocked {
				r.reset()
				r.note = "已完成 " + shortVersion(v.status.ID)
			}
		}
	}
	return tick
}
