package tui

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"jig/core"
	"jig/workflow"
)

const maxWorkflowDraftBytes = 1 << 20

type activeWorkflowMsg struct {
	generation uint64
	request    uint64
	definition workflow.Definition
	err        error
}

type workflowDraftMsg struct {
	generation uint64
	source     string
	raw        []byte
	err        error
}

type workflowOperationMsg struct {
	generation    uint64
	action        string
	expected      string
	publication   core.Publication
	err           error
	active        workflow.Definition
	activeRequest uint64
	activeReadErr error
}

func (m *model) openWorkflow() tea.Cmd {
	m.setPage(pageWorkflow)
	return m.refreshActiveWorkflow()
}

func (m *model) refreshActiveWorkflow() tea.Cmd {
	manager, ok := m.backend.(WorkflowBackend)
	if !ok {
		m.activeWorkflowLoaded = false
		m.activeWorkflowError = "此后端不支持工作流读取"
		m.status = m.activeWorkflowError
		m.syncViewport()
		return nil
	}
	if m.workflowBusy {
		m.status = "工作流操作正在进行，请稍候"
		return nil
	}
	if m.activeWorkflowLoading {
		m.status = "正在读取活跃工作流…"
		return nil
	}
	m.activeWorkflowLoading = true
	m.activeWorkflowRequest++
	request := m.activeWorkflowRequest
	m.activeWorkflowError = ""
	m.status = "正在读取活跃工作流…"
	generation := m.generation
	return func() tea.Msg {
		definition, err := manager.ActiveWorkflow(m.ctx)
		return activeWorkflowMsg{generation: generation, request: request, definition: definition, err: err}
	}
}

func (m *model) loadWorkflowDraft(path string) tea.Cmd {
	path = strings.TrimSpace(path)
	if path == "" {
		m.status = "用法：/workflow load JSON文件路径"
		return nil
	}
	if m.workflowBusy {
		m.status = "工作流操作正在进行，请稍候"
		return nil
	}
	m.workflowBusy = true
	m.status = "正在从客户端文件载入工作流草稿…"
	generation := m.generation
	return func() tea.Msg {
		file, err := os.Open(path)
		if err != nil {
			return workflowDraftMsg{generation: generation, source: path, err: err}
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, maxWorkflowDraftBytes+1))
		if err == nil && len(raw) > maxWorkflowDraftBytes {
			err = fmt.Errorf("workflow file exceeds %d bytes", maxWorkflowDraftBytes)
		}
		return workflowDraftMsg{generation: generation, source: path, raw: raw, err: err}
	}
}

func (m *model) copyWorkflowToDraft(source string) {
	var definition workflow.Definition
	switch source {
	case "active":
		if !m.activeWorkflowLoaded {
			m.status = "活跃工作流尚未读取；先运行 /workflow refresh"
			return
		}
		definition = m.activeWorkflow
	case "session":
		if m.state.ID == "" || len(m.definition.Nodes) == 0 {
			m.status = "当前没有可复制的会话绑定工作流"
			return
		}
		definition = m.definition
	default:
		m.status = "用法：/workflow use active|session"
		return
	}
	raw, err := json.MarshalIndent(definition, "", "  ")
	if err != nil {
		m.status = "无法复制工作流定义：" + err.Error()
		return
	}
	m.setWorkflowDraft(raw, "当前"+map[string]string{"active": "活跃工作流", "session": "会话绑定工作流"}[source])
	m.status = "已复制为草稿；当前活跃版本未改变"
}

func (m *model) setWorkflowDraft(raw []byte, source string) {
	m.workflowDraft = append(m.workflowDraft[:0], raw...)
	m.workflowDraftSource = source
	m.workflowDraftVersion = ""
	m.workflowValidatedVersion = ""
	m.workflowDiagnostic = ""
	definition, err := workflow.Parse(raw)
	if err != nil {
		m.workflowDiagnostic = err.Error()
		return
	}
	m.workflowDraftVersion = definition.Version
}

func (m *model) runWorkflowOperation(action string) tea.Cmd {
	manager, ok := m.backend.(WorkflowBackend)
	if !ok {
		m.status = "此后端不支持工作流校验与发布"
		return nil
	}
	if m.workflowBusy {
		m.status = "工作流操作正在进行，请稍候"
		return nil
	}
	if len(m.workflowDraft) == 0 {
		m.status = "尚无工作流草稿；用 /workflow load PATH 或 /workflow use active|session 载入"
		return nil
	}
	definition, err := workflow.Parse(m.workflowDraft)
	if err != nil {
		m.workflowDraftVersion = ""
		m.workflowValidatedVersion = ""
		m.workflowDiagnostic = err.Error()
		m.status = "工作流草稿无效，原文已保留：" + err.Error()
		m.syncViewport()
		return nil
	}
	m.workflowDraftVersion = definition.Version
	m.workflowDiagnostic = ""
	if action == "publish" && m.workflowValidatedVersion != definition.Version {
		m.status = "请先运行 /workflow validate；草稿只有在同版本校验通过后才能发布"
		return nil
	}
	if action != "validate" && action != "publish" {
		m.status = "未知的工作流操作"
		return nil
	}
	m.workflowBusy = true
	if action == "validate" {
		m.status = "正在调用核心校验工作流草稿…"
	} else {
		m.status = "正在调用核心发布工作流草稿…"
	}
	generation := m.generation
	expected := definition.Version
	raw := append([]byte(nil), m.workflowDraft...)
	activeRequest := m.activeWorkflowRequest
	if action == "publish" {
		m.activeWorkflowRequest++
		m.activeWorkflowLoading = false
		activeRequest = m.activeWorkflowRequest
	}
	return func() tea.Msg {
		if action == "validate" {
			publication, validateErr := manager.ValidateWorkflow(m.ctx, raw)
			return workflowOperationMsg{generation: generation, action: action, expected: expected, publication: publication, err: validateErr}
		}
		publication, publishErr := manager.PublishWorkflow(m.ctx, raw)
		active, activeReadErr := manager.ActiveWorkflow(m.ctx)
		return workflowOperationMsg{
			generation: generation, action: action, expected: expected,
			publication: publication, err: publishErr, active: active, activeRequest: activeRequest, activeReadErr: activeReadErr,
		}
	}
}

func (m *model) updateWorkflowMessage(message tea.Msg) (bool, tea.Cmd) {
	switch msg := message.(type) {
	case activeWorkflowMsg:
		if msg.generation != m.generation || msg.request != m.activeWorkflowRequest {
			return true, nil
		}
		m.activeWorkflowLoading = false
		if msg.err != nil {
			m.activeWorkflowLoaded = false
			m.activeWorkflowError = msg.err.Error()
			if remote, ok := m.backend.(interface{ Remote() bool }); ok && remote.Remote() && strings.Contains(msg.err.Error(), "not_found") {
				m.activeWorkflowError = "远程服务不支持活跃工作流读取，请升级服务（" + msg.err.Error() + "）"
			}
			m.status = "活跃工作流读取失败：" + m.activeWorkflowError
		} else {
			m.activeWorkflow = msg.definition
			m.activeWorkflowLoaded = true
			m.activeWorkflowError = ""
			m.status = "活跃工作流已刷新 · " + shortVersion(msg.definition.Version)
		}
		m.syncViewport()
		return true, nil
	case workflowDraftMsg:
		if msg.generation != m.generation {
			return true, nil
		}
		m.workflowBusy = false
		if msg.err != nil {
			m.status = "工作流草稿载入失败；已有草稿保留：" + msg.err.Error()
			m.syncViewport()
			return true, nil
		}
		m.setWorkflowDraft(msg.raw, msg.source)
		if m.workflowDiagnostic != "" {
			m.status = "已载入草稿并保留解析诊断：" + m.workflowDiagnostic
		} else {
			m.status = "已从客户端文件载入草稿 · " + shortVersion(m.workflowDraftVersion)
		}
		m.syncViewport()
		return true, nil
	case workflowOperationMsg:
		if msg.generation != m.generation {
			return true, nil
		}
		m.workflowBusy = false
		if msg.action == "validate" {
			if msg.err != nil {
				m.workflowValidatedVersion = ""
				m.workflowDiagnostic = msg.err.Error()
				m.status = "工作流校验失败，草稿已保留：" + msg.err.Error()
			} else if msg.publication.Version != msg.expected {
				m.workflowValidatedVersion = ""
				m.workflowDiagnostic = fmt.Sprintf("校验返回版本 %s，与草稿版本 %s 不一致", msg.publication.Version, msg.expected)
				m.status = "工作流校验结果不匹配，草稿已保留：" + m.workflowDiagnostic
			} else {
				m.workflowValidatedVersion = msg.publication.Version
				m.workflowDiagnostic = ""
				m.status = "工作流校验通过 · " + shortVersion(msg.publication.Version) + "；活跃版本未改变"
			}
			m.log = append(m.log, m.status)
			m.syncViewport()
			return true, nil
		}
		if msg.activeRequest == m.activeWorkflowRequest && msg.activeReadErr == nil {
			m.activeWorkflow = msg.active
			m.activeWorkflowLoaded = true
			m.activeWorkflowError = ""
		} else if msg.activeRequest == m.activeWorkflowRequest {
			m.activeWorkflowLoaded = false
			m.activeWorkflowError = msg.activeReadErr.Error()
		}
		if msg.err != nil {
			switch {
			case msg.activeReadErr != nil:
				m.status = fmt.Sprintf("发布请求未确认（%v）；活跃版本读取也失败（%v），草稿已保留；先运行 /workflow refresh 核对状态", msg.err, msg.activeReadErr)
			case msg.active.Version == msg.expected:
				m.status = fmt.Sprintf("发布请求未确认（%v）；重新读取的活跃版本与草稿一致（%s），当前新会话将绑定该活跃版本；当前会话仍绑定 %s", msg.err, shortVersion(msg.active.Version), shortVersion(m.state.WorkflowVersion))
			default:
				m.status = fmt.Sprintf("发布请求未确认（%v）；当前活跃版本 %s 与草稿 %s 不同，草稿已保留；请核对后再决定是否重试", msg.err, shortVersion(msg.active.Version), shortVersion(msg.expected))
			}
			m.workflowDiagnostic = m.status
			m.log = append(m.log, m.status)
			m.syncViewport()
			return true, nil
		}
		if msg.publication.Version != msg.expected {
			m.status = fmt.Sprintf("发布已返回版本 %s，草稿版本为 %s；刷新到的活跃版本为 %s，请核对服务版本", shortVersion(msg.publication.Version), shortVersion(msg.expected), shortVersion(msg.active.Version))
		} else if msg.activeReadErr != nil {
			m.status = fmt.Sprintf("发布响应确认版本 %s；活跃版本刷新失败（%v），当前会话仍绑定 %s", shortVersion(msg.publication.Version), msg.activeReadErr, shortVersion(m.state.WorkflowVersion))
		} else if msg.active.Version == msg.publication.Version {
			m.status = fmt.Sprintf("发布成功 · %s 当前活跃；新会话将绑定此版本，当前会话继续绑定 %s", shortVersion(msg.publication.Version), shortVersion(m.state.WorkflowVersion))
		} else {
			m.status = fmt.Sprintf("本次发布成功 · %s；刷新时活跃版本为 %s（可能有并发发布），新会话将绑定当前活跃版本，当前会话继续绑定 %s", shortVersion(msg.publication.Version), shortVersion(msg.active.Version), shortVersion(m.state.WorkflowVersion))
		}
		m.workflowValidatedVersion = msg.publication.Version
		m.workflowDiagnostic = ""
		m.log = append(m.log, m.status)
		m.syncViewport()
		return true, nil
	default:
		return false, nil
	}
}

func workflowPathArgument(text string) (string, error) {
	argument := strings.TrimSpace(text)
	if argument == "" {
		return "", fmt.Errorf("用法：/workflow load JSON文件路径")
	}
	if strings.HasPrefix(argument, "\"") {
		path, err := strconv.Unquote(argument)
		if err != nil {
			return "", fmt.Errorf("解析 JSON 文件路径：%w", err)
		}
		return path, nil
	}
	if strings.HasPrefix(argument, "'") && strings.HasSuffix(argument, "'") && len(argument) >= 2 {
		return argument[1 : len(argument)-1], nil
	}
	if strings.ContainsAny(argument, "\r\n") {
		return "", fmt.Errorf("文件路径不能包含换行")
	}
	return argument, nil
}

func (m *model) workflowPageContent() []string {
	active := "尚未读取"
	if m.activeWorkflowLoaded {
		active = shortVersion(m.activeWorkflow.Version)
	} else if m.activeWorkflowError != "" {
		active = "读取失败：" + m.activeWorkflowError
	} else if m.activeWorkflowLoading {
		active = "正在读取"
	}
	bound := "无当前会话"
	if m.state.ID != "" {
		bound = shortID(m.state.ID) + " · " + shortVersion(m.state.WorkflowVersion)
	}
	draft := "无"
	if len(m.workflowDraft) > 0 {
		draft = m.workflowDraftSource
		if m.workflowDraftVersion != "" {
			draft += " · " + shortVersion(m.workflowDraftVersion)
		} else {
			draft += " · 未通过本地语法/结构解析"
		}
		if m.workflowValidatedVersion == m.workflowDraftVersion && m.workflowValidatedVersion != "" {
			draft += " · 已校验"
		}
	}
	lines := []string{
		"活跃工作流版本：" + active,
		"当前会话绑定版本：" + bound,
		"当前草稿：" + draft,
		"/workflow load PATH · /workflow validate",
		"/workflow publish · /workflow refresh",
		"/workflow use active|session · /workflow discard",
		"PATH 由客户端载入；发布只影响之后创建的会话。",
	}
	if m.workflowDiagnostic != "" {
		lines = append(lines, "诊断："+m.workflowDiagnostic)
	}
	if m.width > 0 && m.width <= 56 || m.height > 0 && m.height <= 12 {
		return []string{
			"活跃版本：" + active,
			"会话绑定：" + bound,
			"草稿：" + draft,
			"/workflow load PATH",
			"/workflow validate · /workflow publish",
		}
	}
	return lines
}

func (m *model) workflowLogLines() []string {
	lines := make([]string, 0, 32)
	if m.workflowBusy {
		lines = append(lines, mutedStyle.Render("工作流操作进行中；当前草稿不会自动丢弃。"))
	}
	if m.activeWorkflowLoaded {
		lines = append(lines, "活跃工作流定义（版本 "+m.activeWorkflow.Version+"）：")
		lines = append(lines, workflowJSONLines(m.activeWorkflow)...)
	} else if m.activeWorkflowError != "" {
		lines = append(lines, errorStyle.Render("活跃工作流不可用："+m.activeWorkflowError))
	}
	if m.state.ID != "" {
		lines = append(lines, "当前会话绑定定义（"+shortID(m.state.ID)+" · "+m.state.WorkflowVersion+"）：")
		lines = append(lines, workflowJSONLines(m.definition)...)
	}
	if len(m.workflowDraft) > 0 {
		lines = append(lines, "工作流草稿（"+m.workflowDraftSource+"）：")
		if m.workflowDraftVersion == "" {
			lines = append(lines, mutedStyle.Render("原文已保留；由于解析失败，未在终端回显草稿内容。"))
		} else {
			lines = append(lines, strings.Split(string(m.workflowDraft), "\n")...)
		}
	}
	if len(lines) == 0 {
		lines = append(lines, mutedStyle.Render("选择一个配置文件，或从活跃工作流/当前会话复制为草稿。"))
	}
	return append(lines, m.log...)
}

func workflowJSONLines(definition workflow.Definition) []string {
	if len(definition.Nodes) == 0 {
		return []string{mutedStyle.Render("工作流定义暂不可用。")}
	}
	data, err := json.MarshalIndent(definition, "", "  ")
	if err != nil {
		return []string{errorStyle.Render("工作流定义无法显示：" + err.Error())}
	}
	return strings.Split(string(data), "\n")
}
