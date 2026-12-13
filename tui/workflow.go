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

type workflowSaveMsg struct {
	generation uint64
	path       string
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

func (m *model) saveWorkflowDraft(path string) tea.Cmd {
	path = strings.TrimSpace(path)
	if path == "" {
		m.status = "用法：/workflow save JSON文件路径"
		return nil
	}
	if len(m.workflowDraft) == 0 {
		m.status = "当前没有可保存的工作流草稿"
		return nil
	}
	if m.workflowBusy {
		m.status = "工作流操作正在进行，请稍候"
		return nil
	}
	m.workflowBusy = true
	m.status = "正在保存工作流草稿…"
	generation := m.generation
	raw := append([]byte(nil), m.workflowDraft...)
	return func() tea.Msg {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return workflowSaveMsg{generation: generation, path: path, err: err}
		}
		created := true
		defer func() {
			if created {
				_ = os.Remove(path)
			}
		}()
		written, writeErr := file.Write(raw)
		if writeErr == nil && written != len(raw) {
			writeErr = io.ErrShortWrite
		}
		if writeErr == nil {
			writeErr = file.Sync()
		}
		if closeErr := file.Close(); writeErr == nil {
			writeErr = closeErr
		}
		if writeErr != nil {
			return workflowSaveMsg{generation: generation, path: path, err: writeErr}
		}
		created = false
		return workflowSaveMsg{generation: generation, path: path}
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
	m.workflowDraftDirty = true
	m.exitPending = false
	m.status = "已复制为草稿；当前活跃版本未改变"
}

func (m *workflowModel) setWorkflowDraft(raw []byte, source string) {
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

func (m *model) editWorkflowDraft(path string, value []byte) error {
	if err := m.workflowModel.edit(path, value); err != nil {
		return err
	}
	m.exitPending = false
	m.status = "已修改工作流草稿 " + path + "；原始未知字段仍保留，校验结果已清除"
	m.syncViewport()
	return nil
}

func editWorkflowJSON(raw []byte, path string, value []byte) ([]byte, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("工作流草稿必须是合法 JSON 对象：%w", err)
	}
	if root == nil {
		return nil, fmt.Errorf("工作流草稿根值必须是 JSON 对象")
	}
	var valueJSON json.RawMessage
	if err := json.Unmarshal(value, &valueJSON); err != nil {
		return nil, fmt.Errorf("新值必须是一个 JSON 字面量：%w", err)
	}
	if strings.TrimSpace(string(valueJSON)) == "null" {
		return nil, fmt.Errorf("新值不能是 JSON null；请使用目标字段所需的字符串或整数")
	}
	parts := strings.Split(path, ".")
	switch {
	case len(parts) == 2 && parts[0] == "model" && (parts[1] == "model" || parts[1] == "base_url" || parts[1] == "timeout_ms" || parts[1] == "api_key_env"):
		if parts[1] == "timeout_ms" {
			var number int
			if err := json.Unmarshal(valueJSON, &number); err != nil {
				return nil, fmt.Errorf("model.timeout_ms 必须是 JSON 整数")
			}
		} else {
			var text string
			if err := json.Unmarshal(valueJSON, &text); err != nil {
				return nil, fmt.Errorf("model.%s 必须是 JSON 字符串", parts[1])
			}
		}
		var model map[string]json.RawMessage
		if current, ok := root["model"]; ok && !strings.EqualFold(strings.TrimSpace(string(current)), "null") {
			if err := json.Unmarshal(current, &model); err != nil {
				return nil, fmt.Errorf("工作流的 model 字段必须是对象：%w", err)
			}
		}
		if model == nil {
			model = make(map[string]json.RawMessage)
		}
		model[parts[1]] = append(json.RawMessage(nil), valueJSON...)
		encoded, err := json.Marshal(model)
		if err != nil {
			return nil, err
		}
		root["model"] = encoded
	case strings.HasPrefix(path, "nodes.") && strings.HasSuffix(path, ".prompt"):
		nodeID := strings.TrimSuffix(strings.TrimPrefix(path, "nodes."), ".prompt")
		if nodeID == "" {
			return nil, fmt.Errorf("节点 ID 不能为空")
		}
		var prompt string
		if err := json.Unmarshal(valueJSON, &prompt); err != nil {
			return nil, fmt.Errorf("节点提示词必须是 JSON 字符串")
		}
		var nodes []json.RawMessage
		if err := json.Unmarshal(root["nodes"], &nodes); err != nil {
			return nil, fmt.Errorf("工作流的 nodes 字段必须是数组：%w", err)
		}
		found := false
		for index, rawNode := range nodes {
			var node map[string]json.RawMessage
			if err := json.Unmarshal(rawNode, &node); err != nil || node == nil {
				return nil, fmt.Errorf("nodes[%d] 必须是 JSON 对象", index)
			}
			var id string
			if err := json.Unmarshal(node["id"], &id); err != nil || id != nodeID {
				continue
			}
			node["prompt"] = append(json.RawMessage(nil), valueJSON...)
			encoded, err := json.Marshal(node)
			if err != nil {
				return nil, err
			}
			nodes[index] = encoded
			found = true
			break
		}
		if !found {
			return nil, fmt.Errorf("工作流中没有 ID 为 %q 的节点", nodeID)
		}
		encoded, err := json.Marshal(nodes)
		if err != nil {
			return nil, err
		}
		root["nodes"] = encoded
	default:
		return nil, fmt.Errorf("仅支持 model.model|base_url|timeout_ms|api_key_env 或 nodes.NODE_ID.prompt")
	}
	updated, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("编码工作流草稿：%w", err)
	}
	if len(updated) > maxWorkflowDraftBytes {
		return nil, fmt.Errorf("编辑后的工作流草稿超过 %d 字节", maxWorkflowDraftBytes)
	}
	return updated, nil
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
		returnedFromEditor := m.workflowEditorReturned
		m.workflowEditorReturned = false
		m.activeWorkflowLoading = false
		if msg.err != nil {
			m.activeWorkflowLoaded = false
			m.activeWorkflowError = msg.err.Error()
			if remote, ok := m.backend.(interface{ Remote() bool }); ok && remote.Remote() && strings.Contains(msg.err.Error(), "not_found") {
				m.activeWorkflowError = "远程服务不支持活跃工作流读取，请升级服务（" + msg.err.Error() + "）"
			}
			m.status = "活跃工作流读取失败：" + m.activeWorkflowError
			if returnedFromEditor {
				m.status = "网页编辑器已返回，但活跃版本刷新失败；现有草稿保留：" + m.activeWorkflowError
			}
		} else {
			m.activeWorkflow = msg.definition
			m.activeWorkflowLoaded = true
			m.activeWorkflowError = ""
			m.status = "活跃工作流已刷新 · " + shortVersion(msg.definition.Version)
			if returnedFromEditor {
				m.status = "已从网页编辑器返回；活跃版本已刷新 · " + shortVersion(msg.definition.Version) + "；TUI 草稿保留"
			}
		}
		m.syncViewport()
		return true, nil
	case editorStartMsg:
		if msg.generation != m.generation {
			return true, nil
		}
		m.workflowEditorStarting = false
		if msg.err != nil {
			m.status = "网页编辑器启动失败；TUI 草稿保留，可继续使用终端 JSON 路径：" + msg.err.Error()
			m.log = append(m.log, m.status)
			m.syncViewport()
			return true, nil
		}
		handle := msg.handle
		m.workflowEditor = &handle
		if msg.browserErr != nil {
			m.status = fmt.Sprintf("编辑器已启动，但浏览器未能自动打开（%v）；请手动打开 %s。TUI 草稿保留", msg.browserErr, handle.URL)
		} else {
			m.status = "网页编辑器已打开；关闭所有编辑页后会刷新活跃版本，TUI 草稿保留"
		}
		m.syncViewport()
		return true, waitEditor(m.ctx, handle, msg.generation)
	case editorDoneMsg:
		if msg.generation != m.generation {
			return true, nil
		}
		m.workflowEditor = nil
		m.workflowEditorReturned = true
		if msg.err != nil {
			m.log = append(m.log, "网页编辑器服务退出并报告错误："+msg.err.Error())
		}
		return true, m.refreshActiveWorkflow()
	case editorURLMsg:
		if msg.generation != m.generation {
			return true, nil
		}
		if msg.err != nil {
			m.status = fmt.Sprintf("已确认连接编辑器，但浏览器未能自动打开（%v）；请手动打开 %s。编辑后返回运行 /workflow editor returned", msg.err, msg.url)
		} else {
			m.status = "已打开用户确认的编辑器；编辑后返回运行 /workflow editor returned 刷新活跃版本，TUI 草稿保留"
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
		m.workflowDraftDirty = false
		if m.workflowDiagnostic != "" {
			m.status = "已载入草稿并保留解析诊断：" + m.workflowDiagnostic
		} else {
			m.status = "已从客户端文件载入草稿 · " + shortVersion(m.workflowDraftVersion)
		}
		m.syncViewport()
		return true, nil
	case workflowSaveMsg:
		if msg.generation != m.generation {
			return true, nil
		}
		m.workflowBusy = false
		if msg.err != nil {
			m.status = "工作流草稿保存失败；草稿仍保留且目标文件未覆盖：" + msg.err.Error()
		} else {
			m.workflowDraftSource = msg.path
			m.workflowDraftDirty = false
			m.exitPending = false
			m.status = "工作流草稿已保存到新文件：" + msg.path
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
		m.workflowDraftDirty = false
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
		return "", fmt.Errorf("用法：/workflow load|save JSON文件路径")
	}
	if strings.HasPrefix(argument, "\"") {
		path, err := strconv.Unquote(argument)
		if err != nil {
			return "", fmt.Errorf("解析工作流文件路径：%w", err)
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

func workflowSetArguments(text string) (string, []byte, error) {
	argument := strings.TrimSpace(strings.TrimPrefix(text, "/workflow set"))
	fields := strings.Fields(argument)
	if len(fields) < 2 {
		return "", nil, fmt.Errorf("用法：/workflow set model.FIELD JSON_VALUE 或 /workflow set nodes.NODE_ID.prompt JSON_STRING")
	}
	path := fields[0]
	valueStart := strings.Index(argument, path) + len(path)
	value := strings.TrimSpace(argument[valueStart:])
	if value == "" {
		return "", nil, fmt.Errorf("新值必须是一个 JSON 字面量")
	}
	return path, []byte(value), nil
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
		if m.workflowDraftDirty {
			draft += " · 有未保存修改"
		}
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
		"/workflow editor · /workflow load PATH",
		"/workflow set model.FIELD JSON_VALUE",
		"/workflow set nodes.NODE_ID.prompt JSON_STRING",
		"model.api_key_env 只填写环境变量名，绝不填写凭据值。",
		"/workflow validate · /workflow publish · /workflow save PATH",
		"/workflow use active|session · /workflow refresh · /workflow discard",
		"路径由客户端载入；发布只影响新会话，现有会话保持绑定版本。",
	}
	if m.workflowEditorConfirmURL {
		lines = append(lines, "确认该编辑器与当前 TUI 使用同一服务/数据库后，再输入 /workflow editor confirm same-store。")
	}
	if m.editorOptions.EditorURL != "" {
		lines = append(lines, "已配置外部编辑器地址；连接前需确认同一服务和数据库。返回后运行 /workflow editor returned。")
	} else if m.editorOptions.StartEditor == nil {
		lines = append(lines, "本平台未提供网页编辑器；使用终端 JSON 草稿编辑、校验与发布。")
	}
	if m.workflowDiagnostic != "" {
		lines = append(lines, "诊断："+m.workflowDiagnostic)
	}
	if m.width > 0 && m.width <= 56 || m.height > 0 && m.height <= 12 {
		return []string{
			"活跃版本：" + active,
			"会话绑定：" + bound + " · 草稿：" + draft,
			"/workflow editor · /workflow load PATH",
			"/workflow set model.FIELD JSON_VALUE / nodes.ID.prompt",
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
	if m.workflowEditorStarting {
		lines = append(lines, mutedStyle.Render("正在启动网页编辑器；TUI 草稿会保留。"))
	}
	if m.workflowEditor != nil {
		lines = append(lines, "网页编辑器正在运行："+m.workflowEditor.URL)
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

func (m *workflowModel) edit(path string, value []byte) error {
	if len(m.workflowDraft) == 0 {
		return fmt.Errorf("尚无草稿；先用 /workflow load PATH 或 /workflow use active|session 载入")
	}
	if m.workflowBusy {
		return fmt.Errorf("工作流操作正在进行，请稍候")
	}
	updated, err := editWorkflowJSON(m.workflowDraft, path, value)
	if err != nil {
		return err
	}
	m.setWorkflowDraft(updated, m.workflowDraftSource)
	m.workflowDraftDirty = true
	return nil
}
