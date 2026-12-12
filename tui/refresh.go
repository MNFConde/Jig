package tui

import (
	"context"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"jig/session"
)

type refreshState struct {
	cancel      context.CancelFunc
	paused      bool
	reconnected bool
	explicit    bool
}

type refreshMsg struct {
	generation uint64
	epoch      uint64
	sessionID  string
	after      int64
	state      session.Session
	events     []session.Event
	cursor     int64
	err        error
}

func (m *model) stopRefresh() {
	if m.refreshState.cancel != nil {
		m.refreshState.cancel()
	}
	m.refreshState = refreshState{}
}

func (m *model) checkStatus(fields []string) tea.Cmd {
	if len(fields) != 1 {
		m.status = "用法：/status"
		return nil
	}
	if m.state.ID == "" {
		m.status = "当前没有可核对的会话"
		return nil
	}
	m.status = "正在核对已提交状态…"
	m.refreshState.explicit = true
	return m.refresh()
}

func (m *model) refreshAfterEvent() tea.Cmd {
	if m.refreshState.paused {
		m.status = "状态读取失败，输入 /status 重新核对"
		return nil
	}
	return m.refresh()
}

func (m *model) refreshAfterReconnect() tea.Cmd {
	if m.refreshState.cancel != nil {
		m.refreshState.reconnected = true
		return nil
	}
	return m.refresh()
}

// Only Update schedules reads. Concurrent event notifications share the
// running read, and its returned cursor tells us whether it caught up.
func (m *model) refresh() tea.Cmd {
	if m.refreshState.cancel != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.refreshState.cancel = cancel
	m.refreshState.paused = false
	msg := refreshMsg{sessionID: m.state.ID, generation: m.generation, epoch: m.writeEpoch, after: m.cursor}
	backend := m.backend
	return func() tea.Msg {
		defer cancel()
		msg.state, msg.events, msg.cursor, msg.err = backend.ReadEventBatch(ctx, msg.sessionID, msg.after)
		return msg
	}
}

func (m *model) handleRefresh(msg refreshMsg) tea.Cmd {
	if msg.generation != m.generation || msg.sessionID != m.state.ID {
		return nil
	}
	m.refreshState.cancel = nil
	// A read started before the write response or reconnection cannot
	// settle that operation, even when the durable cursor did not move.
	if msg.epoch != m.writeEpoch || m.refreshState.reconnected {
		m.refreshState.reconnected = false
		return m.refresh()
	}
	if msg.err == nil && msg.cursor < msg.after {
		msg.err = fmt.Errorf("事件游标回退：%d < %d", msg.cursor, msg.after)
	}
	if msg.err == nil && msg.cursor >= m.cursor && (msg.state.ID != m.state.ID || msg.state.Revision < m.state.Revision) {
		msg.err = fmt.Errorf("返回的会话或修订与当前状态不符")
	}
	if msg.err != nil {
		m.logOperation("refresh_session", msg.err)
		m.refreshState = refreshState{paused: true}
		m.status = "状态读取失败：" + msg.err.Error() + "，输入 /status 重新核对"
		return nil
	}
	if msg.cursor < m.cursor {
		return m.refresh()
	}
	m.acceptState(msg.state)
	for _, event := range msg.events {
		m.applyEvent(event)
	}
	if msg.cursor > m.cursor {
		m.cursor = msg.cursor
	}
	if m.refreshState.explicit {
		m.status = fmt.Sprintf("会话状态：%s（revision %d）", m.state.Status, m.state.Revision)
		m.refreshState.explicit = false
	}
	m.syncViewport()
	return m.afterRefresh()
}
