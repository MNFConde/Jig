package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"jig/workflow"
)

func (m *model) refreshRuntimeSettings() tea.Cmd {
	reader, ok := m.backend.(RuntimeSettingsBackend)
	if !ok {
		m.runtimeSettingsError = "当前后端不支持运行配置读取"
		m.status = m.runtimeSettingsError
		m.syncViewport()
		return nil
	}
	if m.runtimeSettingsLoading || m.runtimeSettingsBusy {
		m.status = "运行配置操作正在进行，请稍候"
		return nil
	}
	m.runtimeSettingsLoading = true
	m.runtimeSettingsGeneration++
	generation := m.runtimeSettingsGeneration
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		settings, err := reader.RuntimeSettings(requestCtx)
		return runtimeSettingsMsg{generation: generation, settings: settings, err: err}
	}
}

func (m *model) updateRuntimeModel(model *workflow.ModelConfig) tea.Cmd {
	setter, canUpdate := m.backend.(RuntimeModelBackend)
	reader, canRead := m.backend.(RuntimeSettingsBackend)
	if !canUpdate || !canRead || m.runtimeSettings.ReadOnly {
		m.status = "远程服务端运行配置为只读；请在服务端入口调整，或编辑并发布工作流模型设置"
		m.syncViewport()
		return nil
	}
	if m.runtimeSettingsBusy || m.runtimeSettingsLoading {
		m.status = "运行配置操作正在进行，请稍候"
		return nil
	}
	m.runtimeSettingsBusy = true
	m.runtimeSettingsGeneration++
	generation := m.runtimeSettingsGeneration
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := setter.SetRuntimeModel(requestCtx, model); err != nil {
			return runtimeSettingsMsg{generation: generation, err: err}
		}
		settings, err := reader.RuntimeSettings(requestCtx)
		return runtimeSettingsMsg{generation: generation, settings: settings, err: err, updated: err == nil}
	}
}

func (m *model) openRuntimeModelSetup() tea.Cmd {
	if _, ok := m.backend.(RuntimeModelBackend); !ok || m.runtimeSettings.ReadOnly {
		m.status = "远程服务端运行配置为只读；请在服务端入口调整，或编辑并发布工作流模型设置"
		m.syncViewport()
		return nil
	}
	if m.runtimeSettingsBusy {
		m.status = "运行模型设置正在应用，请稍候"
		return nil
	}
	if !m.runtimeSettingsLoaded {
		m.runtimeModelPendingInput = "/settings model"
		return m.refreshRuntimeSettings()
	}
	fields := make(map[string]string, len(setupNames))
	for _, key := range setupNames {
		fields[key] = runtimeValue(m.runtimeSettings.Values, key).Value
	}
	form := newSetupModel(fields, "", runtimeSetupModel)
	form.inSession = true
	if m.ctx != nil {
		form.ctx = m.ctx
	}
	form.showField(1)
	form.input.Width = max(1, m.width-4)
	m.runtimeModelSetup = form
	return form.Init()
}

func parseRuntimeModel(raw string, current RuntimeSettings) (*workflow.ModelConfig, error) {
	type modelInput struct {
		Model     *string `json:"model"`
		BaseURL   *string `json:"base_url"`
		APIKeyEnv *string `json:"api_key_env"`
		TimeoutMS *int    `json:"timeout_ms"`
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var input modelInput
	if err := decoder.Decode(&input); err != nil {
		return nil, fmt.Errorf("模型设置必须是合法 JSON 对象：%w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("模型设置只能包含一个 JSON 对象")
		}
		return nil, fmt.Errorf("模型设置 JSON 末尾无效：%w", err)
	}
	if input.Model == nil || input.BaseURL == nil {
		return nil, fmt.Errorf("模型设置必须提供 model 和 base_url")
	}
	apiKeyEnv := runtimeValue(current.Values, "api-key-env").Value
	if input.APIKeyEnv != nil {
		apiKeyEnv = *input.APIKeyEnv
	}
	timeout := runtimeTimeout(current.Values)
	if input.TimeoutMS != nil {
		timeout = *input.TimeoutMS
	}
	return &workflow.ModelConfig{
		Model: strings.TrimSpace(*input.Model), BaseURL: strings.TrimSpace(*input.BaseURL),
		APIKeyEnv: strings.TrimSpace(apiKeyEnv), TimeoutMS: timeout,
	}, nil
}

func runtimeTimeout(values map[string]RuntimeValue) int {
	if value := runtimeValue(values, "model-timeout-ms").Value; value != "" {
		if timeout, err := strconv.Atoi(value); err == nil && timeout > 0 {
			return timeout
		}
	}
	return 30000
}

func runtimeValue(values map[string]RuntimeValue, key string) RuntimeValue {
	if values == nil {
		return RuntimeValue{Source: "unknown"}
	}
	if value, ok := values[key]; ok {
		return value
	}
	return RuntimeValue{Source: "unknown"}
}

func (m *settingsModel) settingsPageContent() []string {
	if m.runtimeSettingsLoading {
		return []string{"正在读取运行配置；下方可滚动查看，失败时用 /settings refresh 重试。"}
	}
	if !m.runtimeSettingsLoaded {
		if m.runtimeSettingsError != "" {
			return []string{"运行配置暂不可用；可用 /settings refresh 重试。"}
		}
		return []string{"运行配置尚未读取；输入 /settings refresh 查看当前值及来源。"}
	}
	remote := isRemoteRuntimeSettings(m.runtimeSettings)
	if remote {
		if !m.runtimeSettings.Supported {
			return []string{"远程服务端配置未提供；下方说明旧服务不支持与重试方式。"}
		}
		return []string{"远程 TUI：客户端连接与服务端配置分列显示；服务端配置只读。", "/settings refresh 重试；服务端调整走其 CLI/JIG_ 环境或工作流发布。"}
	}
	return []string{"本地进程：下方显示运行配置有效值及来源。", "/settings model 打开模型表单 · /settings refresh 刷新", "/settings model JSON_OBJECT 或 /settings model off 可直接调整设置。"}
}

func (m *settingsModel) settingsLogLines() []string {
	if !m.runtimeSettingsLoaded {
		if m.runtimeSettingsLoading {
			return []string{mutedStyle.Render("正在读取运行配置…")}
		}
		if m.runtimeSettingsError != "" {
			return []string{errorStyle.Render("运行配置读取失败：" + m.runtimeSettingsError), "可用 /settings refresh 重试；不会回退到另一进程的配置。"}
		}
		return []string{mutedStyle.Render("运行配置尚未读取；用 /settings refresh 查询。")}
	}
	settings := m.runtimeSettings
	remote := isRemoteRuntimeSettings(settings)
	lines := []string{}
	if remote {
		lines = append(lines, "客户端连接与请求工作目录：")
		lines = append(lines, runtimeSettingLine("客户端服务地址", "server", settings.ClientValues))
		lines = append(lines, runtimeSettingLine("客户端请求工作目录（由服务端解释）", "workdir", settings.ClientValues))
		if !settings.Supported {
			lines = append(lines, "服务端配置读取：不支持/未知；其他会话操作仍可用。")
			lines = append(lines, "旧服务可用 /settings refresh 重试；服务端设置需从服务端入口调整。")
		} else {
			lines = append(lines, "服务端运行配置（只读；读取配置不检查模型连通性）：")
		}
	} else {
		lines = append(lines, "/settings model 打开模型表单。保存后用 /new 创建新会话。")
		lines = append(lines, "本地运行配置（来源为启动参数、JIG_ 环境变量、默认值或本次 TUI）：")
	}
	for _, item := range []struct{ label, key string }{
		{"工作目录", "workdir"}, {"数据库（本地路径）", "db"},
		{"模型", "model"}, {"模型地址", "model-base-url"},
		{"模型超时（毫秒）", "model-timeout-ms"}, {"凭据来源", "api-key-env"},
		{"服务监听", "listen"},
	} {
		if remote && item.key == "db" {
			continue
		}
		lines = append(lines, runtimeSettingLine(item.label, item.key, settings.Values))
	}
	if remote {
		lines = append(lines, "远程配置只读；服务端需通过自身 CLI/JIG_ 环境调整。")
		lines = append(lines, "或用 /workflow 编辑、校验并发布模型设置；已有会话仍使用绑定快照。")
	} else {
		lines = append(lines, `示例：/settings model {"model":"模型名","base_url":"http://127.0.0.1:1234/v1"}`)
		lines = append(lines, "/settings model off 清除本进程默认工作流的运行模型。")
		lines = append(lines, "仅在本地模型表单的掩码字段输入 Key；当前会话/自定义工作流保持绑定快照。")
	}
	if errorLine := m.runtimeSettingsErrorLine(); errorLine != "" {
		lines = append(lines, errorLine)
	}
	return lines
}

func isRemoteRuntimeSettings(settings RuntimeSettings) bool {
	return settings.ReadOnly || settings.Scope == "服务端（只读）"
}

func runtimeSettingLine(label, key string, values map[string]RuntimeValue) string {
	value := runtimeValue(values, key)
	display := value.Value
	if display == "" {
		if value.Source == "unknown" || value.Source == "" {
			display = "未知"
		} else {
			display = "未配置"
		}
	}
	if key == "api-key-env" && value.Value != "" {
		display = credentialLabel(value.Value)
	}
	source := value.Source
	if source == "" || source == "unknown" {
		source = "未知"
	}
	return fmt.Sprintf("%s：%s（来源：%s）", label, display, source)
}

func (m *settingsModel) runtimeSettingsErrorLine() string {
	if m.runtimeSettingsError == "" {
		return ""
	}
	return "最近一次读取失败：" + m.runtimeSettingsError + "；可用 /settings refresh 重试。"
}

func (m *model) sessionModelInfo() []string {
	var lines []string
	if m.definition.Simulation == "mock-v1" {
		lines = append(lines, "会话绑定模型：模拟演示（固定 Mock API，无真实工具）")
	} else if m.definition.Model == nil {
		lines = append(lines, "会话绑定模型：未配置（固定响应/离线演示）")
	} else {
		model := m.definition.Model
		lines = append(lines, "会话绑定模型："+model.Model)
		timeout, timeoutSource := model.TimeoutMS, "绑定快照"
		if timeout == 0 {
			timeout, timeoutSource = workflow.DefaultTimeoutMS, "模型默认"
		}
		lines = append(lines, "绑定地址："+model.BaseURL+" · 有效超时："+strconv.Itoa(timeout)+" 毫秒（"+timeoutSource+"）")
		if model.APIKeyEnv == "" {
			lines = append(lines, "凭据引用：未配置（未显示任何凭据值）")
		} else {
			lines = append(lines, "凭据引用："+credentialLabel(model.APIKeyEnv)+"（未显示凭据值）")
		}
	}
	counts := map[string]int{"plan": 0, "split": 0, "phase": 0}
	for _, event := range m.events {
		if _, ok := counts[event.Type]; ok {
			counts[event.Type]++
		}
	}
	lines = append(lines, fmt.Sprintf("已提交执行阶段：plan %d · split %d · phase %d", counts["plan"], counts["split"], counts["phase"]))
	lines = append(lines, "底层模型请求数/延迟：未单独采集 · token 输入/输出：未知")
	return lines
}

func parseSettingsCommand(text string, current RuntimeSettings) (string, *workflow.ModelConfig, error) {
	fields := strings.Fields(text)
	if len(fields) == 1 || len(fields) == 2 && fields[1] == "refresh" {
		return "refresh", nil, nil
	}
	if len(fields) == 2 && fields[1] == "model" {
		return "configure", nil, nil
	}
	if len(fields) == 3 && fields[1] == "model" && fields[2] == "off" {
		return "update", nil, nil
	}
	const prefix = "/settings model"
	if strings.HasPrefix(text, prefix) {
		raw := strings.TrimSpace(strings.TrimPrefix(text, prefix))
		if raw != "" {
			model, err := parseRuntimeModel(raw, current)
			return "update", model, err
		}
	}
	return "", nil, fmt.Errorf("用法：/settings [refresh|model|model off|model JSON_OBJECT]")
}

type runtimeSettingsMsg struct {
	generation uint64
	settings   RuntimeSettings
	err        error
	updated    bool
}

// Update accepts only the current request. A closed dialog invalidates
// reads without pretending an already submitted write was cancelled.
func (m *settingsModel) Update(msg runtimeSettingsMsg) bool {
	if msg.generation != m.runtimeSettingsGeneration {
		return false
	}
	m.runtimeSettingsLoading = false
	m.runtimeSettingsBusy = false
	if msg.err != nil {
		m.runtimeSettingsError = msg.err.Error()
		return true
	}
	m.runtimeSettings = cloneRuntimeSettings(msg.settings)
	m.runtimeSettingsLoaded = true
	m.runtimeSettingsError = ""
	return true
}

func (m *settingsModel) cancelRead() {
	m.runtimeModelPendingInput = ""
	if m.runtimeSettingsLoading {
		m.runtimeSettingsGeneration++
		m.runtimeSettingsLoading = false
	}
}

func (m *settingsModel) View() []string {
	return append(m.settingsPageContent(), m.settingsLogLines()...)
}

func (m *model) handleRuntimeSettings(msg runtimeSettingsMsg) tea.Cmd {
	if !m.settingsModel.Update(msg) {
		return nil
	}
	if msg.err != nil {
		if form := m.runtimeModelSetup; form != nil && form.done {
			form.done = false
			form.diagnostic = msg.err.Error()
			form.showField(1)
			return form.Init()
		}
		m.status = "运行配置读取/调整失败；可用 /settings refresh 重试"
		if m.runtimeModelPendingInput != "" {
			m.runtimeModelPendingInput = ""
			m.status = "读取当前配置失败；未修改模型设置。请 /settings refresh 成功后重新提交"
		}
		m.syncViewport()
		return nil
	}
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
			return m.input.Focus()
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
			return nil
		}
		if action == "configure" {
			return m.openRuntimeModelSetup()
		}
		return m.updateRuntimeModel(model)
	}
	m.syncViewport()
	return nil
}

func (m *model) submitSettings(text string) tea.Cmd {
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
}

func credentialLabel(ref string) string {
	if strings.HasPrefix(ref, "JIG_LOCAL_KEY_") {
		if strings.Contains(strings.TrimPrefix(ref, "JIG_LOCAL_KEY_"), "_") {
			return "本次进程临时 Key"
		}
		return "系统凭据库"
	}
	return "环境变量名 " + ref
}
