package tui

import "jig/session"

// A persistent event may arrive via the stream or a snapshot first. Advance
// the cursor and retire temporary output together, exactly once.
func (m *model) applyEvent(event session.Event) bool {
	if event.Seq <= m.cursor {
		return false
	}
	m.events = append(m.events, event)
	m.cursor = event.Seq
	switch event.Type {
	case "paused", "completed", "clarification_requested", "failed", "pending_confirmation":
		if m.partialOp != "" {
			m.status = "已收到持久事件：" + event.Type
		}
		m.clearOutput(event.Type == "failed" || event.Type == "pending_confirmation")
	}
	return true
}

func (m *model) clearOutput(markUncommitted bool) {
	if markUncommitted && m.partial.Len() > 0 {
		m.log = append(m.log, mutedStyle.Render("[未提交输出] ")+m.partial.String())
	}
	m.partial.Reset()
	m.partialOp = ""
	m.activeNode, m.activeStep = "", 0
}
