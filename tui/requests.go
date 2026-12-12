package tui

import (
	"encoding/json"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"jig/session"
)

type actionMsg struct {
	request    uint64
	generation uint64
	sessionID  string
	state      session.Session
	err        error
	name       string
	inputKind  string
	inputRun   bool
}

func (m *model) perform(name string, action func() (session.Session, error)) tea.Cmd {
	request := m.startWrite()
	m.status = name + "…"
	id, generation := m.state.ID, m.generation
	return func() tea.Msg {
		state, err := action()
		return actionMsg{request: request, generation: generation, sessionID: id, state: state, err: err, name: name}
	}
}

func (m *model) sendInput(text, intent string) tea.Cmd {
	if strings.TrimSpace(text) == "" || !m.allowWrite("input") {
		return nil
	}
	backend, ok := m.backend.(InputBackend)
	if !ok {
		m.status = "当前后端不支持对话输入。可用 /add TEXT 追加消息，再用 /run 推进"
		return nil
	}
	id, revision := m.state.ID, m.state.Revision
	generation := m.generation
	request := m.startWrite()
	m.status = "正在处理输入…"
	return func() tea.Msg {
		turn, err := backend.Input(m.ctx, id, revision, text, intent)
		return actionMsg{request: request, generation: generation, sessionID: id, state: turn.Session, err: err, name: "处理输入",
			inputKind: turn.Kind, inputRun: hasRecovery(turn.Recovery, "run")}
	}
}

func (m *model) advanceSession() tea.Cmd {
	if m.state.Clarification != nil {
		m.status = "请先回复待澄清的问题"
		return nil
	}
	if !m.allowWrite("run") {
		return nil
	}
	id, revision := m.state.ID, m.state.Revision
	return m.perform("推进", func() (session.Session, error) { return m.backend.Advance(m.ctx, id, revision) })
}

func (m *model) submitTask(text string, fields []string) tea.Cmd {
	task := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
	if task == "" {
		m.status = "用法：" + fields[0] + " TEXT"
		return nil
	}
	if fields[0] == "/add" {
		if m.state.Clarification != nil {
			m.status = "请直接回复待澄清的问题"
			return nil
		}
		if !m.allowWrite("run") {
			return nil
		}
		id, revision := m.state.ID, m.state.Revision
		return m.perform("追加消息", func() (session.Session, error) { return m.backend.Append(m.ctx, id, revision, task) })
	}
	return m.sendInput(task, "task")
}

func (m *model) retryAction(fields []string) tea.Cmd {
	if !m.allowWrite("retry") {
		return nil
	}
	action := ""
	if len(fields) > 1 {
		action = fields[1]
	}
	id, revision := m.state.ID, m.state.Revision
	return m.perform("重试授权", func() (session.Session, error) { return m.backend.Retry(m.ctx, id, revision, action) })
}

func (m *model) confirmAction(text string, fields []string) tea.Cmd {
	if !m.allowWrite("confirm") {
		return nil
	}
	if len(fields) < 3 {
		m.status = "用法：/confirm ACTION_KEY JSON_COMMAND_RESULT"
		return nil
	}
	key := fields[1]
	payload := strings.TrimSpace(strings.TrimPrefix(text, "/confirm "+key))
	var parsed json.RawMessage
	if err := json.Unmarshal([]byte(payload), &parsed); err != nil {
		m.status = "确认结果必须是合法 JSON：" + err.Error()
		return nil
	}
	id, revision := m.state.ID, m.state.Revision
	return m.perform("确认动作结果", func() (session.Session, error) {
		return m.backend.Confirm(m.ctx, id, revision, key, parsed)
	})
}
