package tui

import (
	tea "github.com/charmbracelet/bubbletea"
)

type streamMsg struct {
	generation uint64
	sessionID  string
	item       StreamItem
}
type streamClosedMsg struct {
	generation uint64
	sessionID  string
}

func (m *model) watch() tea.Cmd {
	if m.cancelWatch != nil {
		m.cancelWatch()
	}
	channel, cancel := m.backend.Subscribe(m.ctx, m.state.ID, m.cursor)
	m.cancelWatch = cancel
	m.stream = channel
	return nextStream(m.stream, m.state.ID, m.generation)
}

func nextStream(channel <-chan StreamItem, id string, generation uint64) tea.Cmd {
	return func() tea.Msg {
		item, ok := <-channel
		if !ok {
			return streamClosedMsg{generation: generation, sessionID: id}
		}
		return streamMsg{generation: generation, sessionID: id, item: item}
	}
}

func (m *model) handleStream(msg streamMsg) tea.Cmd {
	if msg.generation != m.generation || msg.sessionID != m.state.ID {
		return nil
	}
	item := msg.item
	if item.Ready {
		wasLost := m.streamLost
		m.streamLost = false
		if wasLost {
			m.status = "连接恢复，正在核对已提交状态…"
			m.refreshState.explicit = true
			m.syncViewport()
			return tea.Batch(nextStream(m.stream, m.state.ID, m.generation), m.refreshAfterReconnect())
		}
	}
	if item.Error != nil {
		if !m.streamLost {
			m.logOperation("event_stream", item.Error)
			line := mutedStyle.Render("[流中断] 临时输出已丢弃，正在续接持久事件")
			if len(m.log) == 0 || m.log[len(m.log)-1] != line {
				m.log = append(m.log, line)
			}
		}
		m.streamLost = true
		m.clearOutput(false)
		m.status = "事件流断开，正在按持久游标重连；未提交文本已丢弃"
		m.syncViewport()
		return nextStream(m.stream, m.state.ID, m.generation)
	}
	if item.Output != nil {
		m.handleOutput(*item.Output)
	}
	if item.Event != nil && m.applyEvent(*item.Event) {
		m.syncViewport()
		return tea.Batch(nextStream(m.stream, m.state.ID, m.generation), m.refreshAfterEvent())
	}
	if item.State != nil && item.State.Revision >= m.state.Revision {
		m.acceptState(*item.State)
	}
	return nextStream(m.stream, m.state.ID, m.generation)
}
