package tui

import (
	"context"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"jig/core"
)

func (m *setupModel) testModels() tea.Cmd {
	baseURL := strings.TrimSpace(m.fields["model-base-url"])
	if !core.ValidModelEndpoint(baseURL) {
		m.testOK = false
		m.diagnostic = "请先填写有效的 OpenAI 兼容服务地址，再测试连接。"
		return nil
	}
	if m.ctx == nil {
		m.ctx = context.Background()
	}
	m.invalidateRequest()
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancelRead = cancel
	requestID := m.requestID
	form := m
	ref := strings.TrimSpace(m.resultFields()["api-key-env"])
	m.modelLoading = true
	m.modelPicker = false
	m.testOK = false
	m.diagnostic = "正在显式测试连接并读取模型列表…"
	return func() tea.Msg {
		defer cancel()
		models, err := core.ListModels(ctx, baseURL, ref)
		return setupModelsMsg{form: form, requestID: requestID, models: models, err: err}
	}
}

func (m *setupModel) applyModelListResult(result setupModelsMsg) tea.Cmd {
	if result.form != m || result.requestID != m.requestID || !m.modelLoading {
		return nil
	}
	m.modelLoading = false
	if result.err != nil {
		m.testOK = false
		m.diagnostic = safeModelListError(result.err)
		return nil
	}
	m.testOK = true
	m.models = append([]string(nil), result.models...)
	if len(m.models) == 0 {
		m.diagnostic = "连接成功，但服务没有返回可选模型；可手动填写模型名。"
		return nil
	}
	m.modelIndex = 0
	m.modelPicker = true
	m.diagnostic = "连接成功；用 ↑↓ 选择模型，或 Esc 返回手动填写。"
	return nil
}

func (m *setupModel) handleModelPickerKey(key tea.KeyMsg) (bool, tea.Cmd) {
	if m.modelLoading {
		if key.Type == tea.KeyEsc {
			m.invalidateRequest()
			m.testOK = false
			m.diagnostic = "已取消连接测试；可修改地址或凭据后重试。"
		}
		return true, nil
	}
	if !m.modelPicker {
		return false, nil
	}
	switch key.Type {
	case tea.KeyEsc:
		m.modelPicker = false
		return true, nil
	case tea.KeyUp:
		m.modelIndex = (m.modelIndex + len(m.models) - 1) % len(m.models)
		return true, nil
	case tea.KeyDown:
		m.modelIndex = (m.modelIndex + 1) % len(m.models)
		return true, nil
	case tea.KeyEnter:
		if len(m.models) > 0 {
			m.fields["model"] = m.models[m.modelIndex]
			if m.step == 1 {
				m.input.SetValue(m.fields["model"])
				m.input.CursorEnd()
			}
			m.diagnostic = "已选择模型 " + m.fields["model"] + "；仍可手动修改模型名。"
		}
		m.modelPicker = false
		return true, nil
	}
	return true, nil
}

func (m *setupModel) invalidateRequest() {
	if m.cancelRead != nil {
		m.cancelRead()
		m.cancelRead = nil
	}
	m.requestID++
	m.modelLoading = false
	m.modelPicker = false
}

func safeModelListError(err error) string {
	if err == nil {
		return "连接测试失败；请检查地址、凭据或服务状态。"
	}
	switch err.Error() {
	case "认证失败，请检查凭据":
		return "连接测试失败：认证未通过，请检查凭据来源。"
	case "连接失败，请检查地址和网络":
		return "连接测试失败：请检查服务地址和网络。"
	case "未找到凭据，请检查凭据来源":
		return "连接测试失败：所选凭据不可用，请检查凭据来源。"
	case "模型列表不可用，请手动填写模型名", "模型地址无效":
		return "无法读取模型列表；可手动填写模型名，并检查服务地址。"
	default:
		return "连接测试失败；请检查地址、凭据或服务状态。"
	}
}
