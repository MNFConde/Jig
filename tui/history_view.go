package tui

import (
	"encoding/json"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"jig/session"
)

func (m *model) rebuildLog() {
	if m.page == pageWorkflow {
		m.viewport.SetContent(strings.Join(m.workflowLogLines(), "\n"))
		m.viewport.GotoBottom()
		return
	}
	lines := make([]string, 0, len(m.events)+len(m.log)+len(m.sessions)+1)
	if m.page == pageSettings {
		lines = append(lines, m.settingsLogLines()...)
	}
	if m.page == pageSessions {
		pathKind := "本地路径"
		if remote, ok := m.backend.(interface{ Remote() bool }); ok && remote.Remote() {
			pathKind = "服务端路径"
		}
		lines = append(lines, m.sessionListModel.lines(pathKind)...)
	}
	for _, event := range m.events {
		if line := renderEvent(event); line != "" {
			lines = append(lines, line)
		}
	}
	if m.streamLost {
		lines = append(lines, mutedStyle.Render("[流中断] 临时输出已丢弃，持久事件仍可续传"))
	}
	if m.partial.Len() > 0 {
		lines = append(lines, activeStyle.Render("Agent · 生成中"), mutedStyle.Render("[临时] ")+m.partial.String()+"▌")
	}
	lines = append(lines, m.log...)
	lines = m.appendDiagnosis(lines)
	m.historyModel.show(lines, m.state.ID, m.page)
	if m.page == pageSessions && len(m.sessions) > 0 && !m.sessionBusy {
		m.viewport.SetYOffset(max(0, m.sessionIndex+1-m.viewport.Height/2))
	}
}

func (m *model) syncViewport() {
	if m.width > 0 && m.height > 0 {
		m.viewport.Width = max(1, m.width-2)
		graphRows := 0
		if m.showGraph() {
			graphRows = strings.Count(m.graphView(), "\n") + 1
		}
		m.viewport.Height = max(1, m.height-m.fixedRows()-graphRows)
	}
	m.rebuildLog()
}

func fitText(text string, width int) string {
	if width <= 0 || lipgloss.Width(text) <= width {
		return text
	}
	if width == 1 {
		return "…"
	}
	var b strings.Builder
	columns := 0
	for _, r := range text {
		runeWidth := lipgloss.Width(string(r))
		if columns+runeWidth > width-1 {
			break
		}
		b.WriteRune(r)
		columns += runeWidth
	}
	b.WriteRune('…')
	return b.String()
}

func renderEvent(event session.Event) string {
	var data map[string]json.RawMessage
	_ = json.Unmarshal(event.Data, &data)
	textValue := func(key string) string {
		var value string
		_ = json.Unmarshal(data[key], &value)
		return value
	}
	switch event.Type {
	case "message", "input_message":
		if string(data["derived"]) == "true" {
			return fmt.Sprintf("[%d] 任务上下文：%s", event.Seq, textValue("text"))
		}
		return fmt.Sprintf("[%d] 你：%s", event.Seq, textValue("text"))
	case "conversation_reply":
		return fmt.Sprintf("[%d] Agent：%s", event.Seq, textValue("text"))
	case "mock_tool_call":
		return fmt.Sprintf("[%d] [模拟] 工具调用 %s：%s", event.Seq, textValue("tool"), textValue("arguments"))
	case "mock_tool_result":
		return fmt.Sprintf("[%d] [模拟] 工具结果 %s：%s", event.Seq, textValue("tool"), textValue("result"))
	case "clarification_requested":
		return fmt.Sprintf("[%d] 请澄清：%s", event.Seq, textValue("text"))
	case "plan", "phase":
		return fmt.Sprintf("[%d] Agent [%s]：%s", event.Seq, event.NodeID, textValue("agent_response"))
	case "split":
		return fmt.Sprintf("[%d] 计划 [%s]：%s", event.Seq, event.NodeID, textValue("prompt"))
	case "command":
		return fmt.Sprintf("[%d] 命令 [%s]：%s", event.Seq, event.NodeID, string(event.Data))
	case "failure_diagnostic", "invalid_plan":
		code, message := textValue("code"), textValue("message")
		if message == "" {
			message = "失败原因未知；请检查配置和服务状态。"
		}
		return errorStyle.Render(fmt.Sprintf("[%d] 失败 [%s] 节点 %s · 步骤 %d：%s", event.Seq, code, event.NodeID, event.Step, message))
	case "step_paused", "paused", "workflow_completed", "completed", "failed", "pending_confirmation", "step_completed":
		return fmt.Sprintf("[%d] %s · %s", event.Seq, event.Type, event.NodeID)
	default:
		return fmt.Sprintf("[%d] %s · %s", event.Seq, event.Type, event.NodeID)
	}
}

func (m *model) appendDiagnosis(lines []string) []string {
	for _, action := range m.diagnosis.Actions {
		lines = append(lines, fmt.Sprintf("动作 %s · 结果已知：%t", action.Key, action.HasResult))
	}
	for _, option := range m.diagnosis.Recovery {
		switch option {
		case "retry":
			lines = append(lines, "可用：/retry [动作键]，先核查失败原因和动作结果")
		case "confirm":
			lines = append(lines, "可用：/confirm 动作键 JSON，确认实际结果")
		}
	}
	for _, event := range m.diagnosis.Events {
		if event.Seq == 0 || event.Seq > m.cursor {
			lines = append(lines, renderEvent(event))
		}
	}
	return lines
}

func (m *sessionListModel) lines(pathKind string) []string {
	var lines []string
	switch {
	case m.sessionBusy:
		lines = append(lines, mutedStyle.Render("正在读取会话摘要…"))
	case len(m.sessions) == 0:
		lines = append(lines, mutedStyle.Render("当前页没有会话；/sessions 可重新查询。"))
	default:
		lines = append(lines, "会话摘要（显示短 ID，Enter 使用稳定 ID 打开）：")
		for index, item := range m.sessions {
			updated := "未知"
			if item.UpdatedAt != nil {
				updated = item.UpdatedAt.UTC().Format("2006-01-02 15:04")
			}
			line := fmt.Sprintf("[%d] %s · %s · r%d · 更新 %s · 工作流 %s · %s: %s", index+1, shortID(item.ID), item.Status, item.Revision, updated, shortVersion(item.WorkflowVersion), pathKind, item.WorkDir)
			if index == m.sessionIndex {
				lines = append(lines, activeStyle.Render("▶ "+line))
			} else {
				lines = append(lines, line)
			}
		}
		if m.sessionNext != "" {
			lines = append(lines, mutedStyle.Render("还有更多会话：/sessions next"))
		}
		if len(m.sessionPages) > 1 {
			lines = append(lines, mutedStyle.Render("返回上一页：/sessions prev"))
		}
	}
	return lines
}

func (m *historyModel) scroll(msg tea.KeyMsg) tea.Cmd {
	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	return cmd
}

func (m *historyModel) show(lines []string, id string, current page) {
	follow := m.sessionID != id || m.currentPage != current || m.viewport.AtBottom() || m.viewport.TotalLineCount() == 0
	m.sessionID = id
	m.currentPage = current
	m.viewport.SetContent(strings.Join(lines, "\n"))
	if follow {
		m.viewport.GotoBottom()
	}
}
