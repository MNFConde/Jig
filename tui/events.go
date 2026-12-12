package tui

import (
	"fmt"

	"jig/core"
	"jig/session"
)

// A persistent event may arrive via the stream or a snapshot first. Advance
// the cursor and retire temporary output together, exactly once.
func (m *model) applyEvent(event session.Event) bool {
	if event.Seq <= m.cursor {
		return false
	}
	m.events = append(m.events, event)
	m.cursor = event.Seq
	// A terminal event alone does not identify the operation. With
	// revision-aware streams wait for its end frame or a newer snapshot.
	if m.partialBase != nil {
		return true
	}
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
	if m.partialOp != "" {
		m.retiredOp = m.partialOp
	}
	m.partialBase = nil
	m.partial.Reset()
	m.partialOp = ""
	m.activeNode, m.activeStep = "", 0
}

func (m *model) handleOutput(frame core.OutputFrame) {
	if frame.OperationID == "" || frame.OperationID == m.retiredOp {
		return
	}
	switch frame.Kind {
	case "output_end":
		if frame.OperationID != m.partialOp {
			return
		}
		m.clearOutput(false)
		m.status = "生成已结束，结果以持久记录为准"
	case "output_delta":
		if frame.BaseRevision != nil && (*frame.BaseRevision < m.state.Revision ||
			(m.partialBase != nil && *frame.BaseRevision < *m.partialBase)) {
			return
		}
		if frame.OperationID != m.partialOp {
			if m.partial.Len() > 0 {
				m.log = append(m.log, mutedStyle.Render("未提交输出已中断"))
			}
			m.clearOutput(false)
			m.partialOp, m.partialBase = frame.OperationID, frame.BaseRevision
		}
		m.partial.WriteString(frame.Text)
		m.activeNode, m.activeStep = frame.NodeID, frame.Step
		m.status = fmt.Sprintf("生成中 · %s · 步骤 %d", frame.NodeID, frame.Step)
	default:
		return
	}
	m.syncViewport()
}
