package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"jig/session"
	"jig/workflow"
)

var (
	headingStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("205"))
	mutedStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	errorStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	activeStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("42")).Bold(true)
)

type loadedMsg struct {
	generation uint64
	state      session.Session
	definition workflow.Definition
	events     []session.Event
	cursor     int64
	err        error
}
type actionMsg struct {
	generation uint64
	sessionID  string
	state      session.Session
	err        error
	name       string
}
type refreshMsg struct {
	generation uint64
	sessionID  string
	state      session.Session
	events     []session.Event
	cursor     int64
	err        error
}
type streamMsg struct {
	generation uint64
	sessionID  string
	item       StreamItem
}
type streamClosedMsg struct {
	generation uint64
	sessionID  string
}

type sessionsMsg struct {
	sessions   []session.Session
	err        error
	generation uint64
}

type model struct {
	ctx          context.Context
	backend      Backend
	workDir      string
	initialID    string
	state        session.Session
	definition   workflow.Definition
	events       []session.Event
	cursor       int64
	input        textinput.Model
	viewport     viewport.Model
	width        int
	height       int
	log          []string
	partial      strings.Builder
	partialOp    string
	streamLost   bool
	activeNode   string
	activeStep   int
	loading      bool
	inFlight     bool
	status       string
	cancelWatch  func()
	stream       <-chan StreamItem
	generation   uint64
	newSession   bool
	demoAllowed  bool
	modelAllowed bool
}

// Run opens or creates a session and runs the interactive interface.
func Run(ctx context.Context, backend Backend, workDir, sessionID string) error {
	input := textinput.New()
	input.Placeholder = "输入任务开始；暂停时按 Enter 继续；/switch ID 切换"
	input.Prompt = "> "
	input.CharLimit = 12000
	input.Focus()
	m := model{ctx: ctx, backend: backend, workDir: workDir, initialID: sessionID, input: input, loading: true, status: "正在读取会话…"}
	m.newSession = sessionID == ""
	if selected, ok := backend.(interface{ OfflineSelected() bool }); ok {
		m.demoAllowed = selected.OfflineSelected()
	}
	program := tea.NewProgram(&m, tea.WithContext(ctx), tea.WithAltScreen())
	_, err := program.Run()
	if err != nil {
		return fmt.Errorf("run TUI: %w", err)
	}
	if m.cancelWatch != nil {
		m.cancelWatch()
	}
	return nil
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(textinput.Blink, m.loadSession(m.initialID, m.initialID == ""))
}

func (m *model) loadSession(id string, create bool) tea.Cmd {
	if m.cancelWatch != nil {
		m.cancelWatch()
		m.cancelWatch = nil
	}
	m.generation++
	generation := m.generation
	return func() tea.Msg {
		var state session.Session
		var err error
		if create {
			state, err = m.backend.Create(m.ctx, m.workDir)
		} else {
			state, err = m.backend.Status(m.ctx, id)
		}
		if err != nil {
			return loadedMsg{generation: generation, err: err}
		}
		definition, err := m.backend.Workflow(m.ctx, state.ID)
		if err != nil {
			return loadedMsg{generation: generation, state: state, err: err}
		}
		current, events, cursor, err := m.backend.ReadEventBatch(m.ctx, state.ID, 0)
		if err != nil {
			return loadedMsg{generation: generation, state: state, definition: definition, err: err}
		}
		if current.ID != "" {
			state = current
		}
		return loadedMsg{generation: generation, state: state, definition: definition, events: events, cursor: cursor}
	}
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

func (m *model) refresh() tea.Cmd {
	id, after := m.state.ID, m.cursor
	generation := m.generation
	return func() tea.Msg {
		state, events, cursor, err := m.backend.ReadEventBatch(m.ctx, id, after)
		return refreshMsg{generation: generation, sessionID: id, state: state, events: events, cursor: cursor, err: err}
	}
}

func (m *model) perform(name string, action func() (session.Session, error)) tea.Cmd {
	m.inFlight = true
	m.status = name + "…"
	id, generation := m.state.ID, m.generation
	return func() tea.Msg {
		state, err := action()
		return actionMsg{generation: generation, sessionID: id, state: state, err: err, name: name}
	}
}

func (m *model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.Width = max(20, msg.Width-4)
		m.syncViewport()
		return m, nil
	case loadedMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.status = "读取失败：" + msg.err.Error()
			m.log = append(m.log, errorStyle.Render(m.status))
			if m.state.ID != "" {
				return m, m.watch()
			}
			return m, nil
		}
		m.state, m.definition, m.events, m.cursor = msg.state, msg.definition, msg.events, msg.cursor
		m.inFlight = false
		m.activeNode, m.activeStep = "", 0
		m.partial.Reset()
		m.partialOp = ""
		m.status = "会话已打开"
		m.log = append(m.log, "内置工作流仅支持只读调查，不修改文件或执行命令；自定义工作流按其定义运行。")
		if m.newSession && m.definition.Model == nil && !m.demoAllowed {
			m.status = "工作流使用离线演示（固定响应）；输入 /demo 明确选择后才能操作"
		}
		if m.newSession && m.demoAllowed && m.definition.Model != nil && !m.modelAllowed {
			m.status = "当前工作流绑定真实模型；输入 /model 确认使用，或退出并恢复默认工作流"
		}
		m.syncViewport()
		watch := m.watch()
		if m.state.Status == "failed" || m.state.Status == "pending_confirmation" {
			return m, tea.Batch(watch, m.failure())
		}
		return m, watch
	case actionMsg:
		if msg.generation != m.generation || msg.sessionID != m.state.ID {
			return m, nil
		}
		m.inFlight = false
		if msg.state.ID != "" && msg.state.Revision >= m.state.Revision {
			m.state = msg.state
		}
		if msg.err != nil {
			m.status = msg.name + "失败：" + msg.err.Error()
			m.log = append(m.log, errorStyle.Render(m.status))
			if m.partial.Len() > 0 {
				m.log = append(m.log, mutedStyle.Render("[未提交输出] ")+m.partial.String())
			}
			m.partial.Reset()
			m.partialOp = ""
		} else {
			if msg.name == "开始任务" && msg.state.ID != "" {
				id, revision := msg.state.ID, msg.state.Revision
				return m, m.perform("推进", func() (session.Session, error) { return m.backend.Advance(m.ctx, id, revision) })
			}
			m.status = fmt.Sprintf("%s完成：%s（revision %d）", msg.name, m.state.Status, m.state.Revision)
			m.partial.Reset()
			m.partialOp = ""
			m.activeNode, m.activeStep = "", 0
		}
		if msg.name == "失败查询" {
			return m, nil
		}
		return m, m.refresh()
	case refreshMsg:
		if msg.generation != m.generation || msg.sessionID != m.state.ID {
			return m, nil
		}
		// A refresh can finish after a newer SSE event has already advanced the
		// visible cursor. Its state snapshot predates that event and must not
		// reset the status/revision shown by the terminal. Re-read from the
		// latest cursor so dropping this snapshot cannot lose the final refresh.
		if msg.cursor < m.cursor {
			return m, m.refresh()
		}
		if msg.err != nil {
			m.status = "状态读取失败：" + msg.err.Error()
			return m, nil
		}
		if msg.state.ID != "" && msg.state.Revision >= m.state.Revision {
			m.state = msg.state
		}
		for _, event := range msg.events {
			if event.Seq > m.cursor {
				m.events = append(m.events, event)
				m.cursor = event.Seq
			}
		}
		if msg.cursor > m.cursor {
			m.cursor = msg.cursor
		}
		m.syncViewport()
		if m.state.Status == "failed" || m.state.Status == "pending_confirmation" {
			return m, m.failure()
		}
		return m, nil
	case sessionsMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		if msg.err != nil {
			m.status = "会话列表读取失败：" + msg.err.Error()
			return m, nil
		}
		m.log = append(m.log, "最近创建的会话（使用 /switch ID 打开）：")
		for _, item := range msg.sessions {
			m.log = append(m.log, fmt.Sprintf("%s · %s · %s", item.ID, item.Status, item.WorkDir))
		}
		if len(msg.sessions) == 0 {
			m.log = append(m.log, "暂无会话")
		}
		m.syncViewport()
		return m, nil
	case failureMsg:
		if msg.generation != m.generation || msg.sessionID != m.state.ID {
			return m, nil
		}
		m.status = fmt.Sprintf("失败状态 %s（revision %d）；可恢复操作：%s", msg.failure.Status, msg.failure.Revision, strings.Join(msg.failure.Recovery, ", "))
		for _, action := range msg.failure.Actions {
			m.log = append(m.log, fmt.Sprintf("动作 %s · 结果已知：%t", action.Key, action.HasResult))
		}
		for _, option := range msg.failure.Recovery {
			switch option {
			case "retry":
				m.log = append(m.log, "可用：/retry [动作键]，先核查失败原因和动作结果")
			case "confirm":
				m.log = append(m.log, "可用：/confirm 动作键 JSON，确认实际结果")
			}
		}
		for _, event := range msg.failure.Events {
			m.log = append(m.log, renderEvent(event))
		}
		m.syncViewport()
		return m, nil
	case streamMsg:
		if msg.generation != m.generation || msg.sessionID != m.state.ID {
			return m, nil
		}
		item := msg.item
		if item.Ready {
			wasLost := m.streamLost
			m.streamLost = false
			if wasLost {
				m.status = "连接恢复，正在核对已提交状态…"
				return m, tea.Batch(nextStream(m.stream, m.state.ID, m.generation), m.refresh())
			}
		}
		if item.Error != nil {
			m.streamLost = true
			m.log = append(m.log, mutedStyle.Render("[流中断] 临时输出已丢弃，正在续接持久事件"))
			m.partial.Reset()
			m.partialOp = ""
			m.activeNode, m.activeStep = "", 0
			m.status = "事件流断开，正在按持久游标重连；未提交文本已丢弃"
			return m, nextStream(m.stream, m.state.ID, m.generation)
		}
		if item.Output != nil {
			frame := item.Output
			if frame.Kind == "output_delta" {
				if frame.OperationID != m.partialOp {
					if m.partial.Len() > 0 {
						m.log = append(m.log, mutedStyle.Render("未提交输出已中断"))
					}
					m.partial.Reset()
					m.partialOp = frame.OperationID
				}
				m.partial.WriteString(frame.Text)
				m.activeNode, m.activeStep = frame.NodeID, frame.Step
				m.status = fmt.Sprintf("生成中 · %s · 步骤 %d", frame.NodeID, frame.Step)
				m.syncViewport()
			}
		}
		if item.Event != nil {
			event := *item.Event
			if event.Seq > m.cursor {
				m.events = append(m.events, event)
				m.cursor = event.Seq
				switch event.Type {
				case "paused", "completed":
					m.partial.Reset()
					m.partialOp = ""
					m.activeNode, m.activeStep = "", 0
				case "failed", "pending_confirmation":
					if m.partial.Len() > 0 {
						m.log = append(m.log, mutedStyle.Render("[未提交输出] ")+m.partial.String())
					}
					m.partial.Reset()
					m.partialOp = ""
					m.activeNode, m.activeStep = "", 0
				}
				m.status = "收到已提交事件；正在同步状态…"
				return m, tea.Batch(nextStream(m.stream, m.state.ID, m.generation), m.refresh())
			}
		}
		if item.State != nil && item.State.Revision >= m.state.Revision {
			m.state = *item.State
		}
		return m, nextStream(m.stream, m.state.ID, m.generation)
	case streamClosedMsg:
		if msg.generation != m.generation || msg.sessionID != m.state.ID {
			return m, nil
		}
		m.status = "事件订阅已关闭"
		return m, nil
	case tea.KeyMsg:
		if msg.Type == tea.KeyCtrlC || (msg.Type == tea.KeyRunes && string(msg.Runes) == "\x03") {
			if m.cancelWatch != nil {
				m.cancelWatch()
			}
			return m, tea.Quit
		}
		if msg.Type == tea.KeyEnter {
			text := strings.TrimSpace(m.input.Value())
			m.input.Reset()
			m.input.Focus()
			if text == "" {
				if m.state.Status == "paused" {
					return m, m.submit("/continue")
				}
				return m, nil
			}
			return m, m.submit(text)
		}
		if msg.Type == tea.KeyUp || msg.Type == tea.KeyDown || msg.Type == tea.KeyPgUp || msg.Type == tea.KeyPgDown {
			var cmd tea.Cmd
			m.viewport, cmd = m.viewport.Update(message)
			return m, cmd
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(message)
	return m, cmd
}

func (m *model) submit(text string) tea.Cmd {
	if m.loading && strings.TrimSpace(text) != "/help" {
		m.status = "会话正在读取，请稍候"
		return nil
	}
	fields := strings.Fields(text)
	if len(fields) > 0 && fields[0] == "/model" {
		if m.newSession && m.demoAllowed && m.definition.Model != nil {
			m.modelAllowed = true
			m.status = "已确认使用工作流绑定的模型"
		}
		return nil
	}
	if m.newSession && m.demoAllowed && m.definition.Model != nil && !m.modelAllowed && (len(fields) == 0 || (fields[0] != "/help" && fields[0] != "/sessions" && fields[0] != "/switch" && fields[0] != "/open" && fields[0] != "/new")) {
		m.status = "当前工作流绑定真实模型；输入 /model 确认使用，或退出并恢复默认工作流"
		return nil
	}
	if len(fields) > 0 && fields[0] == "/demo" {
		if m.newSession && m.definition.Model == nil {
			m.demoAllowed = true
			m.status = "已选择离线演示（固定响应，非真实模型）"
		}
		return nil
	}
	if m.newSession && m.definition.Model == nil && !m.demoAllowed && (len(fields) == 0 || (fields[0] != "/help" && fields[0] != "/sessions" && fields[0] != "/switch" && fields[0] != "/open" && fields[0] != "/new")) {
		m.status = "工作流使用固定响应；输入 /demo 选择离线演示"
		return nil
	}
	if len(fields) > 0 && strings.HasPrefix(fields[0], "/") {
		switch fields[0] {
		case "/run", "/continue":
			if m.inFlight || m.state.ID == "" {
				return nil
			}
			id, revision := m.state.ID, m.state.Revision
			return m.perform("推进", func() (session.Session, error) { return m.backend.Advance(m.ctx, id, revision) })
		case "/new":
			m.newSession = true
			m.modelAllowed = false
			m.demoAllowed = false
			if selected, ok := m.backend.(interface{ OfflineSelected() bool }); ok {
				m.demoAllowed = selected.OfflineSelected()
			}
			m.inFlight = false
			m.loading = true
			m.status = "正在创建会话…"
			return m.loadSession("", true)
		case "/switch", "/open":
			if len(fields) != 2 {
				m.status = "用法：/switch SESSION_ID"
				return nil
			}
			id := fields[1]
			m.newSession = false
			m.inFlight = false
			m.loading = true
			m.status = "正在切换会话…"
			return m.loadSession(id, false)
		case "/retry":
			if m.inFlight {
				return nil
			}
			action := ""
			if len(fields) > 1 {
				action = fields[1]
			}
			id, revision := m.state.ID, m.state.Revision
			return m.perform("重试授权", func() (session.Session, error) { return m.backend.Retry(m.ctx, id, revision, action) })
		case "/confirm":
			if len(fields) < 3 || m.inFlight {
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
		case "/sessions":
			lister, ok := m.backend.(interface {
				RecentSessions(context.Context) ([]session.Session, error)
			})
			if !ok {
				m.status = "远程会话列表尚不可用；请使用 /switch ID"
				return nil
			}
			generation := m.generation
			return func() tea.Msg {
				sessions, err := lister.RecentSessions(m.ctx)
				return sessionsMsg{sessions: sessions, err: err, generation: generation}
			}
		case "/failure":
			return m.failure()
		case "/help":
			m.log = append(m.log, "命令：/demo 确认离线演示；/model 确认工作流绑定模型；ready 状态输入任务即可开始；暂停时 Enter 继续；普通文本追加消息；/run 推进一步；/continue 继续；/new 新会话；/sessions 查看会话；/switch ID 切换；/failure 查看恢复选项；/confirm KEY JSON；/retry [KEY]；Ctrl+C 退出。")
			m.syncViewport()
			return nil
		default:
			m.status = "未知命令：" + fields[0] + "（输入 /help 查看）"
			return nil
		}
	}
	if m.inFlight || m.state.ID == "" {
		m.status = "当前不能追加消息"
		return nil
	}
	id, revision := m.state.ID, m.state.Revision
	name := "追加消息"
	if m.state.Status == "ready" {
		name = "开始任务"
	}
	return m.perform(name, func() (session.Session, error) { return m.backend.Append(m.ctx, id, revision, text) })
}

func (m *model) failure() tea.Cmd {
	id, generation := m.state.ID, m.generation
	return func() tea.Msg {
		failure, err := m.backend.Failure(m.ctx, id)
		if err != nil {
			return actionMsg{name: "失败查询", err: err, sessionID: id, generation: generation}
		}
		return failureMsg{failure: failure, sessionID: id, generation: generation}
	}
}

type failureMsg struct {
	failure    session.Failure
	sessionID  string
	generation uint64
}

func (m *model) View() string {
	if m.loading && m.state.ID == "" {
		return "Jig · 交互 TUI\n\n" + m.status + "\n"
	}
	var b strings.Builder
	b.WriteString(headingStyle.Render("Jig · 交互 TUI"))
	b.WriteString("\n")
	if m.state.ID != "" {
		fmt.Fprintf(&b, "会话 %s  ·  %-18s revision %d  ·  工作流 %s\n", m.state.ID, m.state.Status, m.state.Revision, shortVersion(m.state.WorkflowVersion))
		dir := m.state.WorkDir
		if dir == "" {
			dir = "未知（服务端未提供）"
		}
		modelStatus := "离线演示（固定响应，非真实模型）"
		if m.definition.Model != nil {
			modelStatus = "OpenAI 兼容模型 · " + m.definition.Model.Model
		}
		fmt.Fprintf(&b, "工作目录 %s  ·  模型 %s\n", dir, modelStatus)
	}
	if step, total, title := m.currentStep(); total > 0 {
		fmt.Fprintf(&b, "当前步骤 %d/%d · %s\n", step, total, title)
	}
	if m.state.Status == "paused" {
		b.WriteString("已暂停 · 按 Enter 继续 · ")
	}
	b.WriteString(mutedStyle.Render(m.status))
	b.WriteString("\n\n")
	b.WriteString(m.graphView())
	b.WriteString("\n")
	if m.viewport.Height > 0 {
		b.WriteString(m.viewport.View())
	} else {
		b.WriteString(strings.Join(m.log, "\n"))
	}
	b.WriteString("\n\n")
	b.WriteString(m.input.View())
	b.WriteString("\n")
	b.WriteString(mutedStyle.Render("/run /continue /new /sessions /switch ID /demo /model /failure /retry /confirm /help · ↑↓ 滚动 · Ctrl+C 退出"))
	return b.String()
}

func (m *model) graphView() string {
	if len(m.definition.Nodes) == 0 {
		return mutedStyle.Render("流程图暂不可用")
	}
	current := ""
	completed := make(map[string]bool)
	for _, event := range m.events {
		if event.NodeID != "" {
			current = event.NodeID
		}
		if event.Type == "step_completed" {
			completed[event.NodeID] = true
		}
	}
	if m.activeNode != "" {
		current = m.activeNode
	}
	nodes := make(map[string]workflow.Node, len(m.definition.Nodes))
	for _, node := range m.definition.Nodes {
		nodes[node.ID] = node
	}
	parts := make([]string, 0, len(m.definition.Edges))
	for _, edge := range m.definition.Edges {
		from, fromOK := nodes[edge.From]
		to, toOK := nodes[edge.To]
		if !fromOK || !toOK {
			continue
		}
		parts = append(parts, nodeLabel(from, current, completed)+" → "+nodeLabel(to, current, completed))
	}
	allRows := append([]string{"流程（只读）"}, parts...)
	limit := m.graphRowLimit()
	if len(allRows) <= limit {
		return strings.Join(allRows, "\n")
	}
	hidden := len(allRows) - limit + 1
	if limit <= 1 {
		return fmt.Sprintf("流程（只读，已截断：隐藏 %d 条边）", len(parts))
	}
	visibleEdges := limit - 2
	rows := append([]string(nil), allRows[:1+visibleEdges]...)
	rows = append(rows, fmt.Sprintf("… 已截断，隐藏 %d 条边", hidden))
	return strings.Join(rows, "\n")
}

func (m *model) graphRowLimit() int {
	if m.height <= 0 {
		return 1 + len(m.definition.Edges)
	}
	// Keep the title, session header, current-step/status lines, input/footer,
	// and one conversation row visible before allocating space to the graph.
	reserved := 1 + 1 + 1 + 3 + 1
	if m.state.ID != "" {
		reserved += 2
	}
	if _, total, _ := m.currentStep(); total > 0 {
		reserved++
	}
	return max(1, m.height-reserved)
}

func nodeLabel(node workflow.Node, current string, completed map[string]bool) string {
	label := node.ID + "(" + node.Kind + ")"
	if node.ID == current {
		return activeStyle.Render("▶ " + label)
	}
	if completed[node.ID] {
		return "✓ " + label
	}
	return "· " + label
}

func (m *model) currentStep() (int, int, string) {
	var titles []string
	completed := 0
	for _, event := range m.events {
		if event.Type == "split" {
			var payload struct {
				Plan  []workflow.PlanStep `json:"plan"`
				Steps []string            `json:"steps"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				for _, step := range payload.Plan {
					titles = append(titles, step.Title)
				}
				if len(titles) == 0 {
					titles = append(titles, payload.Steps...)
				}
			}
		}
		if event.Type == "step_completed" && event.Step > completed {
			completed = event.Step
		}
	}
	if len(titles) == 0 {
		titles = append(titles, m.definition.Steps...)
	}
	if len(titles) == 0 {
		return 0, 0, ""
	}
	if m.state.Status == "completed" {
		completed = len(titles)
	}
	step := completed + 1
	if m.activeStep > step && m.activeStep <= len(titles) {
		step = m.activeStep
	}
	if step > len(titles) {
		step = len(titles)
	}
	return step, len(titles), titles[step-1]
}

func (m *model) rebuildLog() {
	lines := make([]string, 0, len(m.events)+len(m.log))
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
	m.viewport.SetContent(strings.Join(lines, "\n"))
	m.viewport.GotoBottom()
}

func (m *model) syncViewport() {
	if m.width > 0 && m.height > 0 {
		m.viewport.Width = m.width - 2
		graphRows := strings.Count(m.graphView(), "\n") + 1
		fixedRows := 1 + 1 + 1 + graphRows + 4 // title, status, spacing, graph, viewport separators, input, and footer
		if m.state.ID != "" {
			fixedRows += 2
		}
		if _, total, _ := m.currentStep(); total > 0 {
			fixedRows++
		}
		m.viewport.Height = max(1, m.height-fixedRows)
	}
	m.rebuildLog()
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
	case "message":
		return "你：" + textValue("text")
	case "plan", "phase":
		return fmt.Sprintf("Agent [%s]：%s", event.NodeID, textValue("agent_response"))
	case "split":
		return fmt.Sprintf("计划 [%s]：%s", event.NodeID, textValue("prompt"))
	case "command":
		return fmt.Sprintf("命令 [%s]：%s", event.NodeID, string(event.Data))
	case "failure_diagnostic", "invalid_plan":
		return errorStyle.Render(fmt.Sprintf("失败 [%s]：%s", event.Type, string(event.Data)))
	case "step_paused", "paused", "workflow_completed", "completed", "failed", "pending_confirmation", "step_completed":
		return fmt.Sprintf("[%d] %s · %s", event.Seq, event.Type, event.NodeID)
	default:
		return fmt.Sprintf("[%d] %s · %s", event.Seq, event.Type, event.NodeID)
	}
}

func shortVersion(version string) string {
	if len(version) > 18 {
		return version[:18] + "…"
	}
	return version
}

var _ tea.Model = (*model)(nil)
