package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"jig/session"
	"jig/workflow"
)

type loadedMsg struct {
	generation uint64
	state      session.Session
	definition workflow.Definition
	events     []session.Event
	cursor     int64
	err        error
}

type sessionsMsg struct {
	page        session.SessionPage
	err         error
	generation  uint64
	action      string
	cursor      string
	selectedID  string
	missing     string
	pageCursors []string
}

func (m *model) loadSession(id string, create bool) tea.Cmd {
	m.retiredOp = ""
	m.streamLost = false
	m.loadingSession = id
	m.writeFinishedDuringLoad = false
	m.stopRefresh()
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
		if !create && state.ID != id {
			return loadedMsg{generation: generation, err: fmt.Errorf("session status ID mismatch")}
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
				if pageState.ID != "" && pageState.ID != state.ID {
					return loadedMsg{generation: generation, state: state, definition: definition, err: fmt.Errorf("event page session ID mismatch")}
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
		if current.ID != "" && current.ID != state.ID {
			return loadedMsg{generation: generation, state: state, definition: definition, err: fmt.Errorf("event batch session ID mismatch")}
		}
		for _, event := range events {
			if event.SessionID != "" && event.SessionID != state.ID {
				return loadedMsg{generation: generation, state: state, definition: definition, err: fmt.Errorf("event session ID mismatch")}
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
		seen := map[string]bool{"": true}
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
				return sessionsMsg{missing: query, generation: generation, action: "find"}
			}
			cursor := page.NextCursor
			if seen[cursor] {
				return sessionsMsg{err: fmt.Errorf("分页游标重复"), generation: generation, action: action}
			}
			seen[cursor] = true
			pageCursors = append(pageCursors, cursor)
			page, err = lister.ListSessions(m.ctx, 20, cursor)
		}
		return sessionsMsg{err: err, generation: generation, action: "find"}
	}
}

func (m *model) handleLoaded(msg loadedMsg) tea.Cmd {
	if msg.generation != m.generation {
		return nil
	}
	m.loading = false
	m.logOperation("load_session", msg.err)
	m.switchDraft(msg.state.ID)
	if msg.err != nil {
		if msg.state.ID != "" && msg.state.ID != m.state.ID {
			m.state = msg.state
			m.definition = msg.definition
			m.events = nil
			m.cursor = 0
			m.log = nil
			m.diagnosis = session.Failure{}
			m.clearOutput(false)
		}
		_, m.inFlight = m.pendingWrites[m.state.ID]
		m.requireRefresh = true
		m.writeFinishedDuringLoad = false
		m.status = "读取失败：" + msg.err.Error() + "；可用 /status 重新核对"
		m.log = append(m.log, errorStyle.Render(m.status))
		m.syncViewport()
		if m.state.ID != "" {
			return m.watch()
		}
		return nil
	}
	m.state, m.definition, m.events, m.cursor = msg.state, msg.definition, msg.events, msg.cursor
	_, m.inFlight = m.pendingWrites[m.state.ID]
	m.requireRefresh = m.writeFinishedDuringLoad
	m.writeFinishedDuringLoad = false
	m.diagnosis = session.Failure{}
	m.log = nil
	m.clearOutput(false)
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
	if m.requireRefresh {
		return tea.Batch(watch, m.refresh())
	}
	if m.state.Status == "failed" || m.state.Status == "pending_confirmation" {
		return tea.Batch(watch, m.failure())
	}
	return watch
}

func (m *model) handleSessions(msg sessionsMsg) tea.Cmd {
	if msg.generation != m.generation {
		return nil
	}
	m.sessionBusy = false
	if msg.err != nil {
		m.status = "会话列表读取失败：" + msg.err.Error() + "；可用 /sessions 重试"
		return nil
	}
	if msg.missing != "" {
		m.status = "没有匹配的会话：" + msg.missing + " · /find 重新搜索"
		return nil
	}
	m.sessionListModel.applyPage(msg)
	if len(m.sessions) == 0 {
		m.status = "暂无会话"
	} else if msg.action == "find" {
		m.status = "已定位会话 " + shortID(msg.selectedID) + "；Enter 打开"
	} else {
		m.status = fmt.Sprintf("会话列表 · 本页 %d 条；↑↓选择，Enter 打开", len(m.sessions))
	}
	m.syncViewport()
	return nil
}

func (m *model) createSession() tea.Cmd {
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
	m.loading = true
	m.status = "正在创建会话…"
	return m.loadSession("", true)
}

func (m *model) switchSession(fields []string) tea.Cmd {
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
}

func (m *model) browseSessions(fields []string) tea.Cmd {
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
}

func (m *sessionListModel) applyPage(msg sessionsMsg) {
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
}

func (m *sessionListModel) move(delta int) {
	if n := len(m.sessions); n > 0 {
		m.sessionIndex = (m.sessionIndex + delta + n) % n
	}
}
