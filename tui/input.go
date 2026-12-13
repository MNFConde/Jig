package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (m *model) updateInput(message tea.Msg) tea.Cmd {
	if form := m.runtimeModelSetup; form != nil {
		_, cmd := form.Update(message)
		return cmd
	}
	if m.page == pageSettings || m.page == pagePalette {
		var cmd tea.Cmd
		m.modalInput, cmd = m.modalInput.Update(message)
		return cmd
	}
	var cmd tea.Cmd
	oldValue, oldPosition := m.input.Value(), m.input.Position()
	m.input, cmd = m.input.Update(message)
	if m.input.Value() != oldValue || m.input.Position() != oldPosition {
		m.refreshCommandHint()
		m.syncViewport()
	}
	return cmd
}

func (m *model) submit(text string) tea.Cmd {
	if m.loading && strings.TrimSpace(text) != "/help" {
		m.status = "会话正在读取，请稍候"
		return nil
	}
	fields := strings.Fields(text)
	if m.handleModelChoice(fields) {
		return nil
	}
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return m.sendInput(text, "auto")
	}
	for _, entry := range builtins.commands {
		if entry.name == fields[0] {
			return entry.run(m, text, fields)
		}
	}
	m.status = "未知命令：" + fields[0] + "（输入 /help 查看）"
	return nil
}

func (m *model) handleModelChoice(fields []string) bool {
	var command string
	if len(fields) > 0 {
		command = fields[0]
	}
	switch command {
	case "/latest", "/help", "/sessions", "/switch", "/open", "/new", "/find", "/history", "/workflow", "/settings", "/status":
		return false
	case "/model":
		if m.newSession && m.demoAllowed && m.definition.Model != nil {
			m.modelAllowed = true
			m.status = "已确认使用工作流绑定的模型"
		}
		return true
	}
	if m.newSession && m.demoAllowed && m.definition.Model != nil && !m.modelAllowed {
		m.status = "当前工作流绑定真实模型；输入 /model 确认使用，或退出并恢复默认工作流"
		return true
	}
	if command == "/demo" {
		if m.requireModelChoice {
			m.requireModelChoice = false
			m.preferOfflineDemo = true
			m.status = "已为后续新会话选择离线演示"
		}
		if m.newSession && m.definition.Model == nil {
			m.demoAllowed = true
			m.status = "已选择离线演示（固定响应，非真实模型）"
		}
		return true
	}
	if m.newSession && m.definition.Model == nil && !m.demoAllowed {
		m.status = "工作流使用固定响应；输入 /demo 选择离线演示"
		return true
	}
	return false
}

type inputDraft struct {
	value  string
	cursor int
}

func (m *model) switchDraft(next string) {
	if next == m.state.ID || next == "" {
		return
	}
	if m.drafts == nil {
		m.drafts = make(map[string]inputDraft)
	}
	if m.state.ID != "" {
		if m.input.Value() == "" {
			delete(m.drafts, m.state.ID)
		} else {
			m.drafts[m.state.ID] = inputDraft{m.input.Value(), m.input.Position()}
		}
	}
	draft := m.drafts[next]
	m.input.SetValue(draft.value)
	m.input.SetCursor(draft.cursor)
	m.commandHint = commandHint{}
}
