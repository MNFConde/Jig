package tui

import (
	"context"
	"encoding/json"
	"errors"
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
	inputKind  string
	inputRun   bool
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
	page        session.SessionPage
	err         error
	generation  uint64
	action      string
	cursor      string
	selectedID  string
	pageCursors []string
}

type editorStartMsg struct {
	generation uint64
	handle     EditorHandle
	err        error
	browserErr error
}

type editorDoneMsg struct {
	generation uint64
	err        error
}

type editorURLMsg struct {
	generation uint64
	url        string
	err        error
}

type runtimeSettingsMsg struct {
	generation uint64
	settings   RuntimeSettings
	err        error
	updated    bool
}

type page int

const (
	pageHome page = iota
	pageSessions
	pageWorkflow
	pageSettings
	pageHelp
)

var navigationPages = []page{pageSessions, pageWorkflow, pageSettings}

type model struct {
	ctx                       context.Context
	backend                   Backend
	editorOptions             RunOptions
	workDir                   string
	initialID                 string
	state                     session.Session
	definition                workflow.Definition
	activeWorkflow            workflow.Definition
	activeWorkflowLoaded      bool
	activeWorkflowLoading     bool
	activeWorkflowRequest     uint64
	activeWorkflowError       string
	workflowDraft             []byte
	workflowDraftSource       string
	workflowDraftVersion      string
	workflowValidatedVersion  string
	workflowDiagnostic        string
	workflowBusy              bool
	workflowDraftDirty        bool
	workflowEditorStarting    bool
	workflowEditor            *EditorHandle
	workflowEditorReturned    bool
	workflowEditorConfirmURL  bool
	workflowRemoteEditorOpen  bool
	exitPending               bool
	events                    []session.Event
	cursor                    int64
	input                     textinput.Model
	commandHint               commandHint
	viewport                  viewport.Model
	width                     int
	height                    int
	log                       []string
	partial                   strings.Builder
	partialOp                 string
	streamLost                bool
	activeNode                string
	activeStep                int
	loading                   bool
	inFlight                  bool
	status                    string
	cancelWatch               func()
	stream                    <-chan StreamItem
	generation                uint64
	newSession                bool
	demoAllowed               bool
	modelAllowed              bool
	preferOfflineDemo         bool
	requireModelChoice        bool
	page                      page
	previousPage              page
	modalBasePage             page
	modalBaseNavFocused       bool
	modalInput                textinput.Model
	modalScroll               int
	modalScrollFocused        bool
	navFocused                bool
	navSelection              int
	sessions                  []session.SessionSummary
	sessionNext               string
	sessionPages              []string
	sessionIndex              int
	sessionBusy               bool
	recovery                  []string
	runtimeSettings           RuntimeSettings
	runtimeSettingsLoaded     bool
	runtimeSettingsLoading    bool
	runtimeSettingsBusy       bool
	runtimeSettingsError      string
	runtimeSettingsGeneration uint64
	runtimeModelPendingInput  string
	runtimeModelSetup         *setupModel
}

// Run opens or creates a session and runs the interactive interface.
func Run(ctx context.Context, backend Backend, workDir, sessionID string) error {
	return RunWithOptions(ctx, backend, workDir, sessionID, RunOptions{})
}

// RunWithOptions opens or creates a session and runs the interface with optional
// browser editor integration.
func RunWithOptions(ctx context.Context, backend Backend, workDir, sessionID string, options RunOptions) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	input := textinput.New()
	input.Placeholder = "输入问题或任务 · /task 明确提交任务"
	input.Prompt = "> "
	input.CharLimit = 12000
	input.Focus()
	m := model{ctx: runCtx, backend: backend, editorOptions: options, workDir: workDir, initialID: sessionID, input: input, loading: true, status: "正在读取会话…"}
	m.newSession = sessionID == ""
	m.preferOfflineDemo = options.PreferOfflineDemo
	m.demoAllowed = m.preferOfflineDemo
	m.requireModelChoice = options.RequireModelChoice
	program := tea.NewProgram(&m, tea.WithContext(runCtx), tea.WithAltScreen())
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
	m.sessionBusy = false
	m.workflowBusy = false
	m.activeWorkflowLoading = false
	m.activeWorkflowRequest++
	m.generation++
	generation := m.generation
	return func() tea.Msg {
		var state session.Session
		var err error
		if create {
			if demo, ok := m.backend.(DemoBackend); ok && m.preferOfflineDemo {
				state, err = demo.CreateDemo(m.ctx, m.workDir)
			} else {
				state, err = m.backend.Create(m.ctx, m.workDir)
			}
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
		var current session.Session
		var events []session.Event
		var cursor int64
		if pager, ok := m.backend.(EventPager); ok {
			for {
				pageState, batch, next, pageErr := pager.ReadEventPage(m.ctx, state.ID, cursor, 100)
				if pageErr != nil {
					return loadedMsg{generation: generation, state: state, definition: definition, err: pageErr}
				}
				current = pageState
				events = append(events, batch...)
				if len(batch) < 100 {
					cursor = next
					break
				}
				if next <= cursor {
					return loadedMsg{generation: generation, state: state, definition: definition, err: fmt.Errorf("event page did not advance its cursor")}
				}
				cursor = next
			}
		} else {
			current, events, cursor, err = m.backend.ReadEventBatch(m.ctx, state.ID, 0)
			if err != nil {
				return loadedMsg{generation: generation, state: state, definition: definition, err: err}
			}
		}
		if current.ID != "" {
			state = current
		}
		return loadedMsg{generation: generation, state: state, definition: definition, events: events, cursor: cursor}
	}
}

func (m *model) openSession(id string) tea.Cmd {
	m.setPage(pageSessions)
	m.newSession = false
	m.inFlight = false
	m.loading = true
	m.status = "正在切换会话…"
	return tea.Batch(m.loadSession(id, false), m.input.Focus())
}

func (m *model) resolveSessionID(value string) string {
	if len(value) == 32 {
		return value
	}
	var match string
	for _, item := range m.sessions {
		if strings.HasPrefix(strings.ToLower(item.ID), strings.ToLower(value)) {
			if match != "" {
				m.status = "短 ID 匹配多个会话；请用列表选择或 /find 更具体的摘要"
				return ""
			}
			match = item.ID
		}
	}
	if match != "" {
		return match
	}
	return value
}

func (m *model) loadSessions(action, query string) tea.Cmd {
	lister, ok := m.backend.(SessionLister)
	if !ok {
		m.status = "此后端不支持会话列表；可用 /switch SESSION_ID 打开已知会话"
		return nil
	}
	if m.sessionBusy {
		return nil
	}
	var cursor string
	switch action {
	case "first":
	case "next":
		if m.sessionNext == "" {
			m.status = "已到会话列表末尾"
			return nil
		}
		cursor = m.sessionNext
	case "prev":
		if len(m.sessionPages) < 2 {
			m.status = "当前已是第一页"
			return nil
		}
		cursor = m.sessionPages[len(m.sessionPages)-2]
	case "find":
	default:
		m.status = "未知的会话列表操作"
		return nil
	}
	m.sessionBusy = true
	m.status = "正在读取会话列表…"
	generation := m.generation
	return func() tea.Msg {
		if action != "find" {
			page, err := lister.ListSessions(m.ctx, 20, cursor)
			return sessionsMsg{page: page, err: err, generation: generation, action: action, cursor: cursor}
		}
		needle := strings.ToLower(strings.TrimSpace(query))
		if needle == "" {
			return sessionsMsg{err: fmt.Errorf("用法：/find 关键词"), generation: generation, action: "find"}
		}
		pageCursors := []string{""}
		page, err := lister.ListSessions(m.ctx, 20, "")
		for err == nil {
			for _, item := range page.Items {
				fields := []string{item.ID, item.Status, item.WorkDir, item.WorkflowVersion, fmt.Sprint(item.Revision)}
				if item.UpdatedAt != nil {
					fields = append(fields, item.UpdatedAt.UTC().Format("2006-01-02 15:04"))
				}
				searchable := strings.ToLower(strings.Join(fields, " "))
				if strings.Contains(searchable, needle) {
					return sessionsMsg{page: page, generation: generation, action: "find", cursor: pageCursors[len(pageCursors)-1], selectedID: item.ID, pageCursors: pageCursors}
				}
			}
			if page.NextCursor == "" {
				return sessionsMsg{err: fmt.Errorf("没有匹配的会话：%s", query), generation: generation, action: "find"}
			}
			cursor := page.NextCursor
			pageCursors = append(pageCursors, cursor)
			page, err = lister.ListSessions(m.ctx, 20, cursor)
		}
		return sessionsMsg{err: err, generation: generation, action: "find"}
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
	if handled, cmd := m.updateWorkflowMessage(message); handled {
		return m, cmd
	}
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.Width = max(1, msg.Width-4)
		if m.runtimeModelSetup != nil {
			m.runtimeModelSetup.input.Width = max(1, min(68, msg.Width-8))
		}
		m.modalInput.Width = max(1, min(68, msg.Width-8))
		m.syncViewport()
		return m, nil
	case loadedMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		m.loading = false
		m.logOperation("load_session", msg.err)
		if msg.err != nil {
			if msg.state.ID != "" && msg.state.ID != m.state.ID {
				m.state = msg.state
				m.definition = msg.definition
				m.events = nil
				m.cursor = 0
				m.log = nil
				m.recovery = nil
				m.partial.Reset()
				m.partialOp = ""
			}
			m.status = "读取失败：" + msg.err.Error()
			m.log = append(m.log, errorStyle.Render(m.status))
			if m.state.ID != "" {
				return m, m.watch()
			}
			return m, nil
		}
		m.state, m.definition, m.events, m.cursor = msg.state, msg.definition, msg.events, msg.cursor
		m.inFlight = false
		m.recovery = nil
		m.log = nil
		m.activeNode, m.activeStep = "", 0
		m.partial.Reset()
		m.partialOp = ""
		m.status = "会话已打开"
		if m.definition.Simulation == "mock-v1" {
			m.log = append(m.log, "[模拟] 演示使用固定响应和预设工具结果，不访问工作目录。")
		} else {
			m.log = append(m.log, "内置工作流仅支持只读调查，不修改文件或执行命令；自定义工作流按其定义运行。")
		}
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
		m.logOperation(msg.name, msg.err)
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
			if msg.inputKind == "task" && msg.inputRun && msg.state.ID == m.state.ID &&
				msg.state.Revision == m.state.Revision && m.state.Status == "ready" && m.state.Clarification == nil {
				id, revision := msg.state.ID, msg.state.Revision
				return m, m.perform("推进", func() (session.Session, error) { return m.backend.Advance(m.ctx, id, revision) })
			}
			m.status = fmt.Sprintf("%s完成：%s（revision %d）", msg.name, m.state.Status, m.state.Revision)
			if msg.inputKind == "task" {
				m.status = "已记录任务或回复，输入 /run 或 /continue 推进"
			}
			if m.state.Clarification != nil {
				m.status = "等待澄清，请回复后再推进"
			}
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
			m.logOperation("refresh_session", msg.err)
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
		m.sessionBusy = false
		if msg.err != nil {
			m.status = "会话列表读取失败：" + msg.err.Error() + "；可用 /sessions 重试"
			return m, nil
		}
		m.sessions = msg.page.Items
		m.sessionNext = msg.page.NextCursor
		switch msg.action {
		case "first":
			m.sessionPages = []string{""}
		case "next":
			m.sessionPages = append(m.sessionPages, msg.cursor)
		case "prev":
			if len(m.sessionPages) > 1 {
				m.sessionPages = m.sessionPages[:len(m.sessionPages)-1]
			}
		case "find":
			m.sessionPages = msg.pageCursors
		}
		m.sessionIndex = 0
		if msg.selectedID != "" {
			for index, item := range m.sessions {
				if item.ID == msg.selectedID {
					m.sessionIndex = index
					break
				}
			}
		}
		if len(m.sessions) == 0 {
			m.status = "暂无会话"
		} else if msg.action == "find" {
			m.status = "已定位会话 " + shortID(msg.selectedID) + "；Enter 打开"
		} else {
			m.status = fmt.Sprintf("会话列表 · 本页 %d 条；↑↓选择，Enter 打开", len(m.sessions))
		}
		m.syncViewport()
		return m, nil
	case runtimeSettingsMsg:
		if msg.generation != m.runtimeSettingsGeneration {
			return m, nil
		}
		m.runtimeSettingsLoading = false
		m.runtimeSettingsBusy = false
		if msg.err != nil {
			m.runtimeSettingsError = msg.err.Error()
			if form := m.runtimeModelSetup; form != nil && form.done {
				form.done = false
				form.diagnostic = msg.err.Error()
				form.showField(1)
				return m, form.Init()
			}
			m.status = "运行配置读取/调整失败；可用 /settings refresh 重试"
			if m.runtimeModelPendingInput != "" {
				m.runtimeModelPendingInput = ""
				m.status = "读取当前配置失败；未修改模型设置。请 /settings refresh 成功后重新提交"
			}
			m.syncViewport()
			return m, nil
		}
		m.runtimeSettings = cloneRuntimeSettings(msg.settings)
		m.runtimeSettingsLoaded = true
		m.runtimeSettingsError = ""
		if msg.updated {
			m.status = "本地默认工作流模型设置已更新；仅影响后续新会话"
			if runtimeValue(msg.settings.Values, "model").Value != "" {
				m.preferOfflineDemo = false
				m.requireModelChoice = false
				m.status = "模型设置已保存，请用 /new 创建使用新模型的会话"
			}
			if m.runtimeModelSetup != nil {
				m.runtimeModelSetup = nil
				m.closeModal()
				return m, m.input.Focus()
			}
		} else {
			m.status = "运行配置已刷新"
		}
		if m.runtimeModelPendingInput != "" {
			pending := m.runtimeModelPendingInput
			m.runtimeModelPendingInput = ""
			action, model, err := parseSettingsCommand(pending, m.runtimeSettings)
			if err != nil {
				m.status = err.Error()
				m.syncViewport()
				return m, nil
			}
			if action == "configure" {
				return m, m.openRuntimeModelSetup()
			}
			return m, m.updateRuntimeModel(model)
		}
		m.syncViewport()
		return m, nil
	case failureMsg:
		if msg.generation != m.generation || msg.sessionID != m.state.ID {
			return m, nil
		}
		m.status = fmt.Sprintf("失败状态 %s（revision %d）；可恢复操作：%s", msg.failure.Status, msg.failure.Revision, strings.Join(msg.failure.Recovery, ", "))
		m.recovery = append(m.recovery[:0], msg.failure.Recovery...)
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
			m.logOperation("event_stream", item.Error)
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
			if m.workflowDraftDirty && !m.exitPending {
				m.exitPending = true
				m.status = "工作流草稿有未保存修改；用 /workflow save PATH 保存或 /workflow discard 丢弃，再按 Ctrl+C 确认退出。"
				m.syncViewport()
				return m, m.input.Focus()
			}
			if m.cancelWatch != nil {
				m.cancelWatch()
			}
			return m, tea.Quit
		}
		if form := m.runtimeModelSetup; form != nil {
			if form.done {
				return m, nil
			}
			if msg.Type == tea.KeyEsc {
				m.runtimeModelSetup = nil
				m.status = "已取消模型配置"
				return m, m.modalInput.Focus()
			}
			_, cmd := form.Update(msg)
			if form.done {
				return m, m.updateRuntimeModel(form.result)
			}
			return m, cmd
		}
		if msg.Type == tea.KeyF1 {
			m.showHelp()
			return m, nil
		}
		if m.page == pageHelp || m.page == pageSettings {
			return m, m.updateModalKey(msg)
		}
		if !m.navFocused && m.commandHintKey(msg) {
			m.syncViewport()
			return m, nil
		}
		if msg.Type == tea.KeyTab {
			m.navFocused = !m.navFocused
			if m.navFocused {
				m.input.Blur()
				m.syncViewport()
				return m, nil
			}
			m.syncViewport()
			return m, m.input.Focus()
		}
		if msg.Type == tea.KeyEsc {
			if m.page == pageHelp {
				m.setPage(m.previousPage)
				return m, m.input.Focus()
			} else if m.page != pageHome {
				m.setPage(pageHome)
			} else if m.navFocused {
				m.navFocused = false
				m.syncViewport()
				return m, m.input.Focus()
			} else {
				m.navFocused = true
				m.input.Blur()
				m.syncViewport()
			}
			return m, nil
		}
		if m.navFocused {
			switch msg.Type {
			case tea.KeyUp, tea.KeyLeft:
				m.navSelection = (m.navSelection + len(navigationPages) - 1) % len(navigationPages)
				m.syncViewport()
				return m, nil
			case tea.KeyDown, tea.KeyRight:
				m.navSelection = (m.navSelection + 1) % len(navigationPages)
				m.syncViewport()
				return m, nil
			case tea.KeyEnter:
				next := navigationPages[m.navSelection]
				m.setPage(next)
				if next == pageSessions {
					m.input.Focus()
					return m, m.loadSessions("first", "")
				}
				if next == pageWorkflow {
					return m, tea.Batch(m.refreshActiveWorkflow(), m.input.Focus())
				}
				return m, tea.Batch(m.refreshRuntimeSettings(), m.input.Focus())
			case tea.KeyRunes:
				switch string(msg.Runes) {
				case "1", "2", "3":
					selection := int(msg.Runes[0] - '1')
					m.navSelection = selection
					m.setPage(navigationPages[selection])
					if selection == 0 {
						m.input.Focus()
						return m, m.loadSessions("first", "")
					}
					if selection == 1 {
						return m, tea.Batch(m.refreshActiveWorkflow(), m.input.Focus())
					}
					return m, tea.Batch(m.refreshRuntimeSettings(), m.input.Focus())
				case "h", "H", "0":
					m.setPage(pageHome)
					return m, m.input.Focus()
				case "?":
					m.showHelp()
					return m, m.input.Focus()
				}
			}
		}
		if m.loading && m.state.ID == "" {
			if msg.Type == tea.KeyEnter {
				m.status = "会话正在读取，请稍候"
			}
			return m, nil
		}
		if msg.Type == tea.KeyEnter {
			if m.loading {
				m.status = "会话正在读取，请稍候"
				return m, nil
			}
			text := strings.TrimSpace(m.input.Value())
			m.input.Reset()
			m.commandHint = commandHint{}
			m.input.Focus()
			m.exitPending = false
			if text == "" {
				if m.page == pageSessions && len(m.sessions) > 0 && m.sessionIndex < len(m.sessions) {
					return m, m.openSession(m.sessions[m.sessionIndex].ID)
				}
				if m.state.Status == "paused" && m.state.Clarification == nil {
					return m, m.submit("/continue")
				}
				return m, nil
			}
			return m, m.submit(text)
		}
		if msg.Type == tea.KeyUp || msg.Type == tea.KeyDown || msg.Type == tea.KeyPgUp || msg.Type == tea.KeyPgDown {
			if m.page == pageSessions && !m.navFocused && len(m.sessions) > 0 && (msg.Type == tea.KeyUp || msg.Type == tea.KeyDown) {
				if msg.Type == tea.KeyUp {
					m.sessionIndex = (m.sessionIndex + len(m.sessions) - 1) % len(m.sessions)
				} else {
					m.sessionIndex = (m.sessionIndex + 1) % len(m.sessions)
				}
				m.syncViewport()
				return m, nil
			}
			var cmd tea.Cmd
			m.viewport, cmd = m.viewport.Update(message)
			return m, cmd
		}
	}
	if form := m.runtimeModelSetup; form != nil {
		_, cmd := form.Update(message)
		return m, cmd
	}
	if m.page == pageSettings {
		var cmd tea.Cmd
		m.modalInput, cmd = m.modalInput.Update(message)
		return m, cmd
	}
	var cmd tea.Cmd
	oldValue, oldPosition := m.input.Value(), m.input.Position()
	m.input, cmd = m.input.Update(message)
	if m.input.Value() != oldValue || m.input.Position() != oldPosition {
		m.refreshCommandHint()
		m.syncViewport()
	}
	return m, cmd
}

func (m *model) setPage(next page) {
	if next != pageSettings && m.runtimeModelPendingInput == "/settings model" {
		m.runtimeModelPendingInput = ""
	}
	if next == pageHelp {
		m.showHelp()
		return
	}
	if next == pageSettings {
		if m.page != pageSettings && m.page != pageHelp {
			m.modalBasePage = m.page
			m.modalBaseNavFocused = m.navFocused
		}
		m.page = pageSettings
		m.modalScroll = 0
		m.modalScrollFocused = false
		m.modalInput = textinput.New()
		m.modalInput.Prompt = "> "
		m.modalInput.Placeholder = "/settings model 或 /settings refresh"
		m.modalInput.CharLimit = 12000
		m.modalInput.Width = max(1, min(68, m.width-8))
		m.modalInput.Focus()
		return
	}
	m.page = next
	m.navFocused = false
	for i, item := range navigationPages {
		if item == next {
			m.navSelection = i
			break
		}
	}
	m.syncViewport()
}

func (m *model) showHelp() {
	if m.page != pageHelp {
		m.previousPage = m.page
		if m.page != pageSettings {
			m.modalBasePage = m.page
			m.modalBaseNavFocused = m.navFocused
		}
	}
	m.page = pageHelp
	m.modalScroll = 0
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
	if m.newSession && m.demoAllowed && m.definition.Model != nil && !m.modelAllowed && (len(fields) == 0 || (fields[0] != "/help" && fields[0] != "/sessions" && fields[0] != "/switch" && fields[0] != "/open" && fields[0] != "/new" && fields[0] != "/find" && fields[0] != "/history" && fields[0] != "/workflow" && fields[0] != "/settings")) {
		m.status = "当前工作流绑定真实模型；输入 /model 确认使用，或退出并恢复默认工作流"
		return nil
	}
	if len(fields) > 0 && fields[0] == "/demo" {
		if m.requireModelChoice {
			m.requireModelChoice = false
			m.preferOfflineDemo = true
			m.status = "已为后续新会话选择离线演示"
		}
		if m.newSession && m.definition.Model == nil {
			m.demoAllowed = true
			m.status = "已选择离线演示（固定响应，非真实模型）"
		}
		return nil
	}
	if m.newSession && m.definition.Model == nil && !m.demoAllowed && (len(fields) == 0 || (fields[0] != "/help" && fields[0] != "/sessions" && fields[0] != "/switch" && fields[0] != "/open" && fields[0] != "/new" && fields[0] != "/find" && fields[0] != "/history" && fields[0] != "/workflow" && fields[0] != "/settings")) {
		m.status = "工作流使用固定响应；输入 /demo 选择离线演示"
		return nil
	}
	if len(fields) > 0 && strings.HasPrefix(fields[0], "/") {
		switch fields[0] {
		case "/run", "/continue":
			if m.state.Clarification != nil {
				m.status = "请先回复待澄清的问题"
				return nil
			}
			if m.inFlight || m.state.ID == "" {
				return nil
			}
			id, revision := m.state.ID, m.state.Revision
			return m.perform("推进", func() (session.Session, error) { return m.backend.Advance(m.ctx, id, revision) })
		case "/task", "/add":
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
				if m.inFlight || m.state.ID == "" {
					return nil
				}
				id, revision := m.state.ID, m.state.Revision
				return m.perform("追加消息", func() (session.Session, error) { return m.backend.Append(m.ctx, id, revision, task) })
			}
			return m.sendInput(task, "task")
		case "/new":
			if m.runtimeSettingsBusy {
				m.status = "运行模型设置正在应用；完成后再新建会话"
				return nil
			}
			if m.requireModelChoice {
				m.status = "请先用 /settings model 配置模型，或用 /demo 选择离线演示"
				return nil
			}
			m.setPage(pageSessions)
			m.newSession = true
			m.modelAllowed = false
			m.demoAllowed = m.preferOfflineDemo
			m.inFlight = false
			m.loading = true
			m.status = "正在创建会话…"
			return m.loadSession("", true)
		case "/switch", "/open":
			if len(fields) == 1 {
				if m.page == pageSessions && len(m.sessions) > 0 && m.sessionIndex < len(m.sessions) {
					return m.openSession(m.sessions[m.sessionIndex].ID)
				}
				m.status = "用法：/switch SESSION_ID；也可先 /sessions 后选择"
				return nil
			}
			if len(fields) != 2 {
				m.status = "用法：/switch SESSION_ID"
				return nil
			}
			id := m.resolveSessionID(fields[1])
			if id == "" {
				return nil
			}
			return m.openSession(id)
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
			m.setPage(pageSessions)
			action := "first"
			if len(fields) > 1 {
				switch fields[1] {
				case "next":
					action = "next"
				case "prev":
					action = "prev"
				default:
					m.status = "用法：/sessions [next|prev]"
					return nil
				}
			}
			return m.loadSessions(action, "")
		case "/find":
			query := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
			return m.loadSessions("find", query)
		case "/workflow":
			m.setPage(pageWorkflow)
			if len(fields) == 1 {
				return m.refreshActiveWorkflow()
			}
			switch fields[1] {
			case "active", "refresh":
				if len(fields) != 2 {
					m.status = "用法：/workflow refresh"
					return nil
				}
				return m.refreshActiveWorkflow()
			case "load":
				path, err := workflowPathArgument(strings.TrimSpace(strings.TrimPrefix(text, "/workflow load")))
				if err != nil {
					m.status = err.Error()
					return nil
				}
				return m.loadWorkflowDraft(path)
			case "use":
				if len(fields) != 3 {
					m.status = "用法：/workflow use active|session"
					return nil
				}
				m.copyWorkflowToDraft(fields[2])
				m.syncViewport()
				return nil
			case "validate", "publish":
				if len(fields) != 2 {
					m.status = "用法：/workflow validate|publish"
					return nil
				}
				return m.runWorkflowOperation(fields[1])
			case "set":
				path, value, err := workflowSetArguments(text)
				if err != nil {
					m.status = err.Error()
					return nil
				}
				if err := m.editWorkflowDraft(path, value); err != nil {
					m.status = "工作流编辑失败；草稿未改变：" + err.Error()
					m.syncViewport()
				}
				return nil
			case "save":
				path, err := workflowPathArgument(strings.TrimSpace(strings.TrimPrefix(text, "/workflow save")))
				if err != nil {
					m.status = err.Error()
					return nil
				}
				return m.saveWorkflowDraft(path)
			case "editor":
				if len(fields) == 2 {
					return m.startWorkflowEditor()
				}
				if len(fields) == 3 && fields[2] == "returned" {
					return m.workflowEditorReturnedCommand()
				}
				if len(fields) == 4 && fields[2] == "confirm" && fields[3] == "same-store" {
					return m.confirmWorkflowEditorURL()
				}
				m.status = "用法：/workflow editor [confirm same-store|returned]"
				return nil
			case "discard":
				if len(fields) != 2 {
					m.status = "用法：/workflow discard"
					return nil
				}
				if m.workflowBusy {
					m.status = "工作流操作正在进行，暂不能丢弃草稿"
					return nil
				}
				m.workflowDraft = nil
				m.workflowDraftSource = ""
				m.workflowDraftVersion = ""
				m.workflowValidatedVersion = ""
				m.workflowDiagnostic = ""
				m.workflowDraftDirty = false
				m.exitPending = false
				m.status = "已显式丢弃工作流草稿"
				m.syncViewport()
				return nil
			default:
				m.status = "用法：/workflow [refresh|load PATH|use active|session|set PATH JSON_VALUE|save PATH|validate|publish|editor|discard]"
				return nil
			}
		case "/settings":
			m.setPage(pageSettings)
			action, selectedModel, err := parseSettingsCommand(text, m.runtimeSettings)
			if err != nil {
				m.status = err.Error()
				m.syncViewport()
				return nil
			}
			if action == "refresh" {
				return m.refreshRuntimeSettings()
			}
			if action == "configure" {
				return m.openRuntimeModelSetup()
			}
			if selectedModel != nil && !m.runtimeSettingsLoaded {
				m.runtimeModelPendingInput = text
				cmd := m.refreshRuntimeSettings()
				if !m.runtimeSettingsLoading {
					m.runtimeModelPendingInput = ""
					return nil
				}
				m.status = "正在读取当前配置，读取成功后应用模型设置"
				return cmd
			}
			return m.updateRuntimeModel(selectedModel)
		case "/history":
			if m.state.ID == "" {
				m.status = "当前没有可刷新的会话历史"
				return nil
			}
			return m.openSession(m.state.ID)
		case "/failure":
			return m.failure()
		case "/help":
			m.showHelp()
			return nil
		default:
			m.status = "未知命令：" + fields[0] + "（输入 /help 查看）"
			return nil
		}
	}
	return m.sendInput(text, "auto")
}

func (m *model) sendInput(text, intent string) tea.Cmd {
	if m.inFlight || m.state.ID == "" || strings.TrimSpace(text) == "" {
		return nil
	}
	backend, ok := m.backend.(InputBackend)
	if !ok {
		m.status = "当前后端不支持对话输入。可用 /add TEXT 追加消息，再用 /run 推进"
		return nil
	}
	id, revision := m.state.ID, m.state.Revision
	generation := m.generation
	m.inFlight = true
	m.status = "正在处理输入…"
	return func() tea.Msg {
		turn, err := backend.Input(m.ctx, id, revision, text, intent)
		return actionMsg{generation: generation, sessionID: id, state: turn.Session, err: err, name: "处理输入",
			inputKind: turn.Kind, inputRun: hasRecovery(turn.Recovery, "run")}
	}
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
	if m.page == pageHelp || m.page == pageSettings {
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
		for _, line := range m.pageContent() {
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
	status := m.status
	if m.state.Clarification != nil {
		status = "等待澄清 · " + m.state.Clarification.Text
	} else if m.state.Status == "paused" {
		status = "已暂停 · 按 Enter 继续 · " + status
	}
	b.WriteString(mutedStyle.Render(fitText(status, m.width)))
	b.WriteByte('\n')
	if !compact {
		b.WriteByte('\n')
	}
	b.WriteString(m.navigationView())
	b.WriteByte('\n')
	for _, line := range m.pageContent() {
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
	switch m.page {
	case pageSessions:
		return "会话"
	case pageWorkflow:
		return "工作流"
	case pageSettings:
		return "设置"
	case pageHelp:
		return "帮助"
	default:
		return "首页"
	}
}

func (m *model) navigationView() string {
	items := []string{"[1] 会话", "[2] 工作流", "[3] 设置"}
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

func (m *model) pageContent() []string {
	switch m.page {
	case pageSessions:
		lines := []string{"↑↓选择 · Enter 打开/恢复 · /sessions [next|prev] 分页 · /find 关键词 搜索 · /history 刷新历史 · /new 新建"}
		if m.state.ID != "" {
			switch {
			case m.state.Clarification != nil:
				lines = append(lines, "当前会话等待澄清，请直接回复问题。")
			case m.state.Status == "paused":
				lines = append(lines, "当前会话已暂停：按 Enter 或 /continue 推进一次。")
			case m.state.Status == "failed":
				if hasRecovery(m.recovery, "retry") {
					lines = append(lines, "当前会话失败：/failure 查看诊断；当前可用 /retry [动作键]。")
				} else {
					lines = append(lines, "当前会话失败：/failure 查看诊断；暂无可用的自动恢复操作。")
				}
			case m.state.Status == "pending_confirmation":
				available := make([]string, 0, len(m.recovery))
				for _, operation := range m.recovery {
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
		if (m.width > 0 && m.width <= 56) || (m.height > 0 && m.height <= 12) {
			return []string{
				"Tab导航 · ↑↓选择 · 1–3直达 · Enter打开 · Esc返回。",
				"会话：/new /sessions /find /switch ID /history。",
				"工作流：/workflow · /workflow set model.FIELD JSON_VALUE。",
				"网页：/workflow editor · /workflow save PATH · /workflow publish。",
				"设置 /settings refresh；本地 model JSON|off；恢复 /failure /confirm /retry。",
			}
		}
		return []string{
			"Tab 导航 · ↑↓选择 · 1–3直达 · Enter打开 · Esc返回 · F1帮助。",
			"会话：/new /sessions /find /switch ID /history。",
			"工作流：/workflow；/workflow set model.FIELD JSON_VALUE 或 nodes.ID.prompt JSON_STRING。",
			"网页：/workflow editor；保存：/workflow save PATH；外部地址需确认同一数据库，返回用 /workflow editor returned。",
			"设置：/settings model 打开本地模型表单；/settings refresh 刷新设置。",
			"对话：直接输入或回复问题；/task TEXT 明确提交任务；/run 和 /continue 推进。",
			"失败：/failure /confirm KEY JSON /retry；/demo /model；Ctrl+C退出。",
		}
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
	if m.navFocused {
		return "↑↓选择 · 1–3直达 · Enter打开 · Tab输入 · Esc返回"
	}
	if m.width > 0 && m.width <= 56 {
		return "Tab导航 · F1帮助 · /help命令 · Ctrl+C退出"
	}
	return "Tab 导航 · ↑↓ 选择 · Enter 打开 · F1 帮助 · Esc 返回 · Ctrl+C 退出"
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
		rows := 5 + len(m.pageContent())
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

func (m *model) graphView() string {
	definition := m.definition
	title := "流程（只读）"
	if m.page == pageWorkflow {
		definition = workflow.Definition{}
		title = "活跃工作流流程（只读）"
		if m.activeWorkflowLoaded {
			definition = m.activeWorkflow
		}
	}
	if len(definition.Nodes) == 0 {
		return mutedStyle.Render(fitText("流程图暂不可用", m.width))
	}
	current := ""
	completed := make(map[string]bool)
	if m.page != pageWorkflow {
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
	}
	nodes := make(map[string]workflow.Node, len(definition.Nodes))
	for _, node := range definition.Nodes {
		nodes[node.ID] = node
	}
	parts := make([]string, 0, len(definition.Edges))
	nodeWidth := 0
	if m.width > 0 {
		nodeWidth = max(3, (m.width-3)/2)
	}
	for _, edge := range definition.Edges {
		from, fromOK := nodes[edge.From]
		to, toOK := nodes[edge.To]
		if !fromOK || !toOK {
			continue
		}
		parts = append(parts, nodeLabel(from, current, completed, nodeWidth)+" → "+nodeLabel(to, current, completed, nodeWidth))
	}
	allRows := append([]string{fitText(title, m.width)}, parts...)
	limit := m.graphRowLimit()
	if len(allRows) <= limit {
		return strings.Join(allRows, "\n")
	}
	hidden := len(allRows) - limit + 1
	if limit <= 1 {
		return fitText(fmt.Sprintf("流程（只读，已截断：隐藏 %d 条边）", len(parts)), m.width)
	}
	visibleEdges := limit - 2
	rows := append([]string(nil), allRows[:1+visibleEdges]...)
	rows = append(rows, fitText(fmt.Sprintf("… 已截断，隐藏 %d 条边", hidden), m.width))
	return strings.Join(rows, "\n")
}

func (m *model) graphRowLimit() int {
	if m.height <= 0 {
		return 1 + len(m.definition.Edges)
	}
	// Leave at least one row for the conversation viewport.
	return max(1, m.height-m.fixedRows()-1)
}

func nodeLabel(node workflow.Node, current string, completed map[string]bool, width int) string {
	label := "· " + node.ID + "(" + node.Kind + ")"
	if node.ID == current {
		label = "▶ " + node.ID + "(" + node.Kind + ")"
		return activeStyle.Render(fitText(label, width))
	}
	if completed[node.ID] {
		label = "✓ " + node.ID + "(" + node.Kind + ")"
	}
	return fitText(label, width)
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
		switch {
		case m.sessionBusy:
			lines = append(lines, mutedStyle.Render("正在读取会话摘要…"))
		case len(m.sessions) == 0:
			lines = append(lines, mutedStyle.Render("当前页没有会话；/sessions 可重新查询。"))
		default:
			lines = append(lines, "会话摘要（显示短 ID，Enter 使用稳定 ID 打开）：")
			pathKind := "本地路径"
			if remote, ok := m.backend.(interface{ Remote() bool }); ok && remote.Remote() {
				pathKind = "服务端路径"
			}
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
	m.viewport.SetContent(strings.Join(lines, "\n"))
	m.viewport.GotoBottom()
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

func (m *model) logOperation(operation string, err error) {
	logger := m.editorOptions.Logger
	if logger == nil {
		return
	}
	mode := "local"
	if _, remote := m.backend.(*HTTPBackend); remote {
		mode = "remote"
	}
	if err == nil {
		logger.Info("jig tui operation", "mode", mode, "operation", operation, "status", "ok")
		return
	}
	code := "operation_failed"
	var apiError *httpAPIError
	if errors.As(err, &apiError) {
		switch apiError.Code {
		case "invalid_request", "not_found", "conflict", "pending_confirmation", "invalid_plan", "execution_error", "internal_error":
			code = apiError.Code
		}
	}
	logger.Warn("jig tui operation", "mode", mode, "operation", operation, "status", "error", "error_code", code)
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func hasRecovery(options []string, want string) bool {
	for _, option := range options {
		if option == want {
			return true
		}
	}
	return false
}

func shortVersion(version string) string {
	if len(version) > 18 {
		return version[:18] + "…"
	}
	return version
}

var _ tea.Model = (*model)(nil)
