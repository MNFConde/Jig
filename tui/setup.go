package tui

import (
	"context"
	"errors"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"jig/core"
	"jig/workflow"
)

const localCredentialPrefix = "JIG_LOCAL_KEY_"

// SetupModel asks for a model configuration or an explicit offline selection.
// The result contains credential references only; secret values stay local.
func SetupModel(ctx context.Context, initial map[string]string, diagnostic string, workDir string, validate func(map[string]string) (*workflow.ModelConfig, error)) (*workflow.ModelConfig, error) {
	m := newSetupModel(initial, diagnostic, validate)
	defer m.cancel()
	m.ctx = ctx
	m.workDir = workDir
	_, err := tea.NewProgram(m, tea.WithContext(ctx), tea.WithAltScreen()).Run()
	if err != nil {
		return nil, err
	}
	if !m.done {
		return nil, errors.New("model setup cancelled")
	}
	return m.result, nil
}

type setupModel struct {
	ctx        context.Context
	workDir    string
	fields     map[string]string
	input      textinput.Model
	step       int
	diagnostic string
	done       bool
	result     *workflow.ModelConfig
	validate   func(map[string]string) (*workflow.ModelConfig, error)
	inSession  bool

	credentialRef       string
	credentialSource    string
	credentialChoice    bool
	credentialInput     string
	pasteEpoch          uint64
	pendingCredential   string
	pendingEndpoint     string
	createdTemporaryRef bool

	modelPicker  bool
	models       []string
	modelIndex   int
	modelLoading bool
	requestID    uint64
	cancelRead   context.CancelFunc
	testOK       bool
}

var setupNames = []string{"model", "model-base-url", "api-key-env", "model-timeout-ms"}
var setupLabels = []string{"模型名", "OpenAI 兼容服务地址", "凭据环境变量名（无鉴权留空）", "超时毫秒（留空为 30000）"}

type setupModelsMsg struct {
	form      *setupModel
	requestID uint64
	models    []string
	err       error
}

func newSetupModel(initial map[string]string, diagnostic string, validate func(map[string]string) (*workflow.ModelConfig, error)) *setupModel {
	fields := make(map[string]string)
	for k, v := range initial {
		fields[k] = v
	}
	m := &setupModel{fields: fields, diagnostic: diagnostic, validate: validate, ctx: context.Background()}
	if strings.HasPrefix(fields["api-key-env"], localCredentialPrefix) {
		m.credentialRef = fields["api-key-env"]
		m.credentialSource = "本地凭据"
		fields["api-key-env"] = ""
	}
	in := textinput.New()
	in.Focus()
	in.CharLimit = 1024
	in.Prompt = "> "
	in.Placeholder = "输入值"
	m.input = in
	return m
}

func (m *setupModel) Init() tea.Cmd { return textinput.Blink }

func (m *setupModel) showField(step int) {
	m.step = step
	m.input.EchoMode = textinput.EchoNormal
	m.input.EchoCharacter = 0
	m.input.Prompt = "> "
	m.input.Placeholder = "输入值"
	m.input.SetValue(m.fields[setupNames[step-1]])
	m.input.CursorEnd()
}

func (m *setupModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if paste, ok := message.(credentialPasteMsg); ok {
		if paste.owner != m || paste.epoch != m.pasteEpoch || m.credentialInput == "" {
			return m, nil
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(paste.value)
		return m, cmd
	}
	if result, ok := message.(setupModelsMsg); ok {
		return m, m.applyModelListResult(result)
	}
	if key, ok := message.(tea.KeyMsg); ok {
		if key.Type == tea.KeyCtrlC {
			m.cancel()
			return m, tea.Quit
		}
		if m.modelLoading || m.modelPicker {
			if handled, cmd := m.handleModelPickerKey(key); handled {
				return m, cmd
			}
		}
		if handled, cmd := m.handleCredentialKey(key); handled {
			return m, cmd
		}
		if key.Type == tea.KeyCtrlT && m.step > 0 {
			m.storeCurrentField()
			return m, m.testModels()
		}
		if key.Type == tea.KeyCtrlK && m.step == 3 {
			m.storeCurrentField()
			m.credentialChoice = true
			m.diagnostic = "本地凭据按模型地址保存；连接测试仅在你显式触发时运行。"
			return m, nil
		}
		if key.Type == tea.KeyEsc {
			if m.step == 1 {
				m.cancel()
				m.credentialRef = ""
				m.credentialSource = ""
			}
			if m.step > 0 {
				m.step--
				if m.step > 0 {
					m.showField(m.step)
				}
				return m, nil
			}
			m.cancel()
			return m, tea.Quit
		}
		if m.step == 0 {
			if key.Paste {
				return m, nil
			}
			switch key.String() {
			case "d":
				m.done = true
				return m, tea.Quit
			case "r":
				m.showField(1)
				return m, nil
			}
			return m, nil
		}
		if m.step == 3 && m.credentialRef != "" && key.Type != tea.KeyShiftTab && key.Type != tea.KeyEnter {
			m.diagnostic = "按 Ctrl+K 更改凭据来源"
			return m, nil
		}
		if key.Type == tea.KeyShiftTab && m.step > 1 {
			m.storeCurrentField()
			m.showField(m.step - 1)
			return m, nil
		}
		if key.Type == tea.KeyEnter {
			m.storeCurrentField()
			if m.step < len(setupNames) {
				m.showField(m.step + 1)
				return m, nil
			}
			return m, m.finishSetup()
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(message)
	return m, cmd
}

func (m *setupModel) storeCurrentField() {
	if m.step <= 0 || m.step > len(setupNames) || m.credentialInput != "" {
		return
	}
	name := setupNames[m.step-1]
	value := strings.TrimSpace(m.input.Value())
	previous := m.fields[name]
	m.fields[name] = value
	if name == "api-key-env" && value != "" {
		m.discardTemporaryCredential()
		m.credentialRef = ""
		m.pendingCredential = ""
		m.pendingEndpoint = ""
		m.credentialSource = "环境变量"
	} else if name == "model-base-url" && previous != value {
		m.discardTemporaryCredential()
		m.pendingCredential = ""
		m.pendingEndpoint = ""
		if strings.HasPrefix(m.credentialRef, localCredentialPrefix) {
			m.credentialRef = ""
			m.credentialSource = ""
		}
	}
}

func (m *setupModel) resultFields() map[string]string {
	fields := make(map[string]string, len(m.fields))
	for key, value := range m.fields {
		fields[key] = value
	}
	if m.credentialRef != "" {
		fields["api-key-env"] = m.credentialRef
	}
	return fields
}

func (m *setupModel) View() string {
	if m.done {
		if m.inSession {
			return "Jig · 模型配置\n正在校验并保存模型设置…\n"
		}
		return ""
	}
	title := "Jig · 模型配置\n"
	if !m.inSession && m.workDir != "" {
		title += "工作目录 " + m.workDir + "\n内置工作流仅支持只读调查，不修改文件或执行命令；自定义工作流按其定义运行。\n"
	}
	if m.diagnostic != "" {
		title += "\n" + m.diagnostic + "\n"
	}
	if m.modelLoading {
		return title + "\n正在测试连接…\nEsc 取消本次读取"
	}
	if m.modelPicker {
		lines := []string{title, "选择模型（连接已成功）："}
		start := max(0, m.modelIndex-3)
		for i := start; i < min(len(m.models), start+4); i++ {
			modelName := m.models[i]
			prefix := "  "
			if i == m.modelIndex {
				prefix = "> "
			}
			lines = append(lines, prefix+modelName)
		}
		lines = append(lines, "↑↓ 选择 · Enter 确认 · Esc 手动填写")
		return strings.Join(lines, "\n")
	}
	if m.credentialChoice {
		return title + "选择凭据来源（当前：" + m.currentCredentialSource() + "）\n" +
			"1 本次掩码输入 · 2 掩码输入并保存到系统凭据库 · 3 复用该地址的已保存 Key\n" +
			"4 最终确认时删除该地址的系统 Key · 5 环境变量 · 6 无鉴权\nEsc 返回 · 保存前校验模型名、地址和超时"
	}
	if m.credentialInput != "" {
		label := "本次使用"
		if m.credentialInput == "save" {
			label = "最终确认时保存到系统凭据库"
		}
		return title + label + "\nKey 输入（掩码）：\n" + m.input.View() + "\nEnter 暂存 · Esc 取消"
	}
	if m.step == 0 {
		return title + "选择：r 配置 OpenAI 兼容服务 · d 离线演示（固定响应，非真实模型） · Esc 退出"
	}
	field := m.input.View()
	if m.step == 3 && m.credentialRef != "" {
		field += "\n当前凭据：" + m.currentCredentialSource() + "（Key 不显示）"
	}
	help := "Ctrl+T 显式测试连接并选择模型 · 模型名仍可手动填写"
	if m.step == 3 {
		help = "Ctrl+K 输入 Key 或选择凭据来源 · Ctrl+T 测试连接"
	}
	if m.pendingCredential != "" {
		help += " · 有待确认的凭据更改"
	}
	return title + setupLabels[m.step-1] + "\n" + field + "\n" + help + "\nEnter 继续 · Shift+Tab 上一项 · Esc 返回"
}

func (m *setupModel) currentCredentialSource() string {
	if m.pendingCredential == "delete" {
		return "待删除系统凭据（需最终确认）"
	}
	if m.pendingCredential == "save" {
		return "待保存系统凭据（临时用于测试）"
	}
	if m.credentialSource != "" {
		return m.credentialSource
	}
	if m.fields["api-key-env"] != "" {
		return "环境变量 " + m.fields["api-key-env"]
	}
	return "无凭据"
}

// runtimeSetupModel shares the core's local configuration contract.
func runtimeSetupModel(fields map[string]string) (*workflow.ModelConfig, error) {
	return core.ParseLocalModel(fields)
}
