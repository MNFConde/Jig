package tui

import (
	"fmt"
	"strings"
)

func (m *model) View() string {
	if m.page == pageHelp || m.page == pageSettings || m.page == pagePalette {
		background := *m
		background.page = m.modalBasePage
		background.navFocused = m.modalBaseNavFocused
		background.syncViewport()
		return m.modalView(background.baseView())
	}
	return m.baseView()
}

func (m *model) baseView() string {
	var b strings.Builder
	pageTitle := "Jig · 交互 TUI · " + m.pageName()
	if m.definition.Simulation == "mock-v1" {
		pageTitle += " · 模拟演示"
	}
	if m.loading && m.state.ID == "" {
		b.WriteString(headingStyle.Render(fitText(pageTitle, m.width)))
		b.WriteByte('\n')
		b.WriteString(mutedStyle.Render(fitText(m.status, m.width)))
		b.WriteByte('\n')
		b.WriteString(m.navigationView())
		b.WriteByte('\n')
		for _, line := range m.visibleDetails() {
			b.WriteString(mutedStyle.Render(fitText(line, m.width)))
			b.WriteByte('\n')
		}
		b.WriteString(mutedStyle.Render(fitText("会话读取期间输入暂不可用。", m.width)))
		b.WriteByte('\n')
		b.WriteString(mutedStyle.Render(fitText(m.footerHint(), m.width)))
		return b.String()
	}
	b.WriteString(headingStyle.Render(fitText(pageTitle, m.width)))
	b.WriteByte('\n')
	compact := m.compactLayout()
	if m.state.ID != "" {
		if compact {
			line := fmt.Sprintf("会话 %s · %s · revision %d", m.state.ID, m.state.Status, m.state.Revision)
			b.WriteString(fitText(line, m.width))
			b.WriteByte('\n')
		} else {
			line := fmt.Sprintf("会话 %s  ·  %-18s revision %d  ·  工作流 %s", m.state.ID, m.state.Status, m.state.Revision, shortVersion(m.state.WorkflowVersion))
			b.WriteString(fitText(line, m.width))
			b.WriteByte('\n')
			dir := m.state.WorkDir
			if dir == "" {
				dir = "未知（服务端未提供）"
			}
			modelStatus := "离线演示（固定响应，非真实模型）"
			if m.definition.Simulation == "mock-v1" {
				modelStatus = "模拟演示 · 固定 Mock API（无真实工具）"
			}
			if m.definition.Model != nil {
				modelStatus = "OpenAI 兼容模型 · " + m.definition.Model.Model
			}
			b.WriteString(fitText(fmt.Sprintf("工作目录 %s  ·  模型 %s", dir, modelStatus), m.width))
			b.WriteByte('\n')
		}
	}
	if m.showCurrentStep() {
		if step, total, title := m.currentStep(); total > 0 {
			line := fmt.Sprintf("当前步骤 %d/%d · %s", step, total, title)
			b.WriteString(fitText(line, m.width))
			b.WriteByte('\n')
		}
	}
	status := m.sessionStatusLine()
	b.WriteString(mutedStyle.Render(fitText(status, m.width)))
	b.WriteByte('\n')
	if !compact {
		b.WriteByte('\n')
	}
	b.WriteString(m.navigationView())
	b.WriteByte('\n')
	for _, line := range m.visibleDetails() {
		b.WriteString(mutedStyle.Render(fitText(line, m.width)))
		b.WriteByte('\n')
	}
	if !compact {
		b.WriteByte('\n')
	}
	if m.showGraph() {
		b.WriteString(m.graphView())
		b.WriteByte('\n')
		if !compact {
			b.WriteByte('\n')
		}
	}
	if m.viewport.Height > 0 {
		b.WriteString(m.viewport.View())
	} else {
		b.WriteString(strings.Join(m.log, "\n"))
	}
	if !compact {
		b.WriteString("\n\n")
	} else {
		b.WriteByte('\n')
	}
	for _, line := range m.commandHintLines() {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString(m.input.View())
	b.WriteString("\n")
	b.WriteString(mutedStyle.Render(fitText(m.footerHint(), m.width)))
	return b.String()
}

func (m *model) pageName() string {
	return builtins.title(m.page)
}

func (m *model) navigationView() string {
	items := make([]string, len(navigationPages))
	for i, id := range navigationPages {
		items[i] = fmt.Sprintf("[%d] %s", i+1, builtins.title(id))
	}
	if m.navFocused {
		items[m.navSelection] = "▶ " + items[m.navSelection]
	} else {
		for i, item := range navigationPages {
			if item == m.page {
				items[i] = "› " + items[i]
			}
		}
	}
	return fitText("导航  "+strings.Join(items, "  "), m.width)
}

// Leave enough space for the status, editor, footer and at least one history row.
func (m *model) visibleDetails() []string {
	lines := m.pageContent()
	if m.height <= 0 {
		return lines
	}
	reserved := 6
	if m.state.ID != "" {
		reserved++
	}
	if m.showGraph() {
		reserved++
	}
	return lines[:min(len(lines), max(0, m.height-reserved))]
}

func (m *model) pageContent() []string {
	switch m.page {
	case pageSessions:
		lines := []string{"↑↓选择 · Enter 打开/恢复 · /sessions [next|prev] 分页 · /find 关键词 搜索 · /history 刷新历史 · /new 新建"}
		if m.state.ID != "" {
			switch {
			case m.inFlight:
				lines = append(lines, "写请求正在执行，可查看历史和诊断。")
			case m.requireRefresh:
				lines = append(lines, "正在核对持久状态，暂不能写入；可用 /status 重查。")
			case m.state.Clarification != nil:
				lines = append(lines, "当前会话等待澄清，请直接回复问题。")
			case m.state.Status == "paused":
				lines = append(lines, "当前会话已暂停：按 Enter 或 /continue 推进一次。")
			case m.state.Status == "failed":
				if hasRecovery(m.diagnosis.Recovery, "retry") {
					lines = append(lines, "当前会话失败：/failure 查看诊断；当前可用 /retry [动作键]。")
				} else {
					lines = append(lines, "当前会话失败：/failure 查看诊断；暂无可用的自动恢复操作。")
				}
			case m.state.Status == "pending_confirmation":
				available := make([]string, 0, len(m.diagnosis.Recovery))
				for _, operation := range m.diagnosis.Recovery {
					switch operation {
					case "confirm":
						available = append(available, "/confirm ACTION_KEY JSON")
					case "retry":
						available = append(available, "/retry [ACTION_KEY]")
					}
				}
				if len(available) == 0 {
					lines = append(lines, "动作结果待确认：正在查询恢复操作；用 /failure 刷新诊断。")
				} else {
					lines = append(lines, "动作结果待确认："+strings.Join(available, " 或 ")+"；用户需明确选择。")
				}
			case m.state.Status == "ready":
				lines = append(lines, "当前会话可追加消息；/run 推进一个步骤。")
			case m.state.Status == "completed":
				lines = append(lines, "当前会话已完成；历史记录可在下方滚动查看。")
			}
		}
		if m.state.ID != "" {
			lines = append(lines, m.sessionModelInfo()...)
		}
		return lines
	case pageWorkflow:
		return m.workflowPageContent()
	case pageSettings:
		return m.settingsPageContent()
	case pageHelp:
		var catalog []string
		for _, c := range builtins.matches("", m.backend) {
			catalog = append(catalog, c.name+" · "+c.label)
		}
		if (m.width > 0 && m.width <= 56) || (m.height > 0 && m.height <= 12) {
			return append([]string{
				"Tab导航 · ↑↓选择 · 1–3直达 · Enter打开 · Esc返回。",
				"会话：/new /sessions /find /switch ID /history。",
				"工作流：/workflow · /workflow set model.FIELD JSON_VALUE。",
				"网页：/workflow editor · /workflow save PATH · /workflow publish。",
				"设置 /settings refresh；本地 model JSON|off；核对 /status，恢复 /failure /confirm /retry。",
			}, catalog...)
		}
		return append([]string{
			"Tab 导航 · ↑↓选择 · 1–3直达 · Enter打开 · Esc返回" + builtins.shortcutHint(pageHelp, "", "帮助") + "。",
			"会话：/new /sessions /find /switch ID /history。",
			"工作流：/workflow；/workflow set model.FIELD JSON_VALUE 或 nodes.ID.prompt JSON_STRING。",
			"网页：/workflow editor；保存：/workflow save PATH；外部地址需确认同一数据库，返回用 /workflow editor returned。",
			"设置：/settings model 打开本地模型表单；/settings refresh 刷新设置。",
			"对话：直接输入或回复问题；/task TEXT 明确提交任务；/run 和 /continue 推进。",
			"核对 /status，失败：/failure /confirm KEY JSON /retry；/demo /model；Ctrl+C退出。",
		}, catalog...)
	default:
		if m.definition.Simulation == "mock-v1" {
			return []string{"模拟演示 · /task 开始 · /task 模拟失败 可体验恢复 · /settings model 配置模型"}
		}
		if m.state.ID != "" && m.definition.Model == nil {
			if _, local := m.backend.(RuntimeModelBackend); local {
				return []string{"离线演示 · 输入 /settings model 配置真实模型；保存后用 /new 创建会话。"}
			}
		}
		return []string{"输入问题或任务；用 Tab 选择会话、工作流或设置。"}
	}
}

func (m *model) footerHint() string {
	if len(m.commandHintLines()) > 0 {
		return "↑↓ 选择 · Enter 补全 · Esc 取消"
	}

	if m.navFocused {
		return "↑↓选择 · 1–3直达 · Enter打开 · Tab输入 · Esc返回"
	}
	if m.width > 0 && m.width <= 56 {
		return "Tab导航" + builtins.shortcutHint(pageHelp, "", "帮助") + builtins.shortcutHint(pagePalette, "", "命令") + " · Ctrl+C退出"
	}
	return "Tab 导航 · ↑↓ 选择 · Enter 打开" + builtins.shortcutHint(pageHelp, " ", "帮助") + builtins.shortcutHint(pagePalette, " ", "命令") + " · Esc 返回 · Ctrl+C 退出"
}

func (m *model) showGraph() bool {
	if m.page == pageWorkflow && m.height > 0 && m.height <= 12 {
		return false
	}
	return m.page == pageHome || m.page == pageSessions || m.page == pageWorkflow
}

func (m *model) compactLayout() bool {
	if m.height <= 0 {
		return false
	}
	normalRows := 8 + len(m.pageContent())
	if m.showGraph() {
		normalRows += 2 // graph spacer and at least one graph row
	}
	if m.state.ID != "" {
		normalRows += 2
	}
	if _, total, _ := m.currentStep(); total > 0 {
		normalRows++
	}
	normalRows++ // at least one conversation row
	return m.height <= max(12, normalRows)
}

func (m *model) showCurrentStep() bool {
	if m.page == pageWorkflow || m.compactLayout() {
		return false
	}
	_, total, _ := m.currentStep()
	return total > 0
}

func (m *model) fixedRows() int {
	return m.baseFixedRows() + len(m.commandHintLines())
}

func (m *model) baseFixedRows() int {
	if m.compactLayout() {
		// title, status, navigation, input and footer
		rows := 5 + len(m.visibleDetails())
		if m.state.ID != "" {
			rows++
		}
		return rows
	}
	// title, status, navigation, separators, input and footer
	rows := 8 + len(m.pageContent())
	if m.showGraph() {
		rows++
	}
	if m.state.ID != "" {
		rows += 2
	}
	if m.showCurrentStep() {
		rows++
	}
	return rows
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func shortVersion(version string) string {
	if len(version) > 18 {
		return version[:18] + "…"
	}
	return version
}

func (m *model) sessionStatusLine() string {
	switch {
	case m.streamLost:
		if strings.HasPrefix(m.status, "事件流断开") {
			return "事件流断开 · /status 核对 · 正在按持久游标重连；未提交文本已丢弃"
		}
		return "事件流断开 · /status 核对 · " + m.status
	case m.requireRefresh || m.refreshState.paused:
		return "/status 重查 · " + m.status
	case m.inFlight || m.loading:
		return m.status
	case m.state.Clarification != nil:
		return "等待澄清 · " + m.state.Clarification.Text
	case m.state.Status == "failed" || m.state.Status == "pending_confirmation":
		return m.status + " · /failure 查看恢复操作"
	case m.state.Status == "paused":
		return "已暂停 · 按 Enter 继续 · " + m.status
	default:
		return m.status
	}
}
