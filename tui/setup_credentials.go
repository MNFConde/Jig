package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"jig/core"
)

type credentialPasteMsg struct {
	owner *setupModel
	epoch uint64
	value tea.Msg
}

func (m *setupModel) handleCredentialKey(key tea.KeyMsg) (bool, tea.Cmd) {
	if m.credentialChoice {
		if !key.Paste {
			m.chooseCredential(key.String())
		}
		return true, nil
	}
	if m.credentialInput == "" {
		return false, nil
	}
	switch key.Type {
	case tea.KeyCtrlV:
		epoch := m.pasteEpoch
		return true, func() tea.Msg { return credentialPasteMsg{owner: m, epoch: epoch, value: textinput.Paste()} }
	case tea.KeyEsc:
		m.clearCredentialInput()
		m.diagnostic = "Key 输入已取消，原凭据保持不变。"
	case tea.KeyEnter:
		if strings.TrimSpace(m.input.Value()) == "" {
			m.diagnostic = "Key 不能为空，请重新输入。"
			return true, nil
		}
		ref, err := core.LocalCredential(m.fields["model-base-url"], "temp", m.input.Value())
		if err != nil {
			m.diagnostic = err.Error()
			return true, nil
		}
		mode := m.credentialInput
		m.clearCredentialInput()
		m.stageCredential(mode, ref, "本次运行")
		m.createdTemporaryRef = true
		m.diagnostic = "Key 已暂存。Ctrl+T 测试连接，Enter 确认设置。"
	default:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(key)
		return true, cmd
	}
	return true, nil
}

func (m *setupModel) chooseCredential(key string) {
	switch key {
	case "esc":
		m.credentialChoice = false
		m.diagnostic = "凭据设置未更改。"
	case "1", "t", "2", "s":
		if !core.ValidModelEndpoint(m.fields["model-base-url"]) {
			m.diagnostic = "请先填写有效的模型服务地址。"
			return
		}
		mode := "temp"
		if key == "2" || key == "s" {
			mode = "save"
		}
		m.showCredentialInput(mode)
	case "3", "l":
		ref, err := core.LocalCredential(m.fields["model-base-url"], "load", "")
		if err != nil {
			m.diagnostic = err.Error()
			return
		}
		m.stageCredential("load", ref, "系统凭据库")
	case "4", "x":
		m.stageCredential("delete", "", "待删除")
		m.diagnostic = "Enter 确认删除此地址的系统凭据，使用该引用的旧会话也会受影响。"
	case "5", "e":
		m.stageCredential("", "", "环境变量")
		m.showField(3)
	case "6", "n":
		m.stageCredential("", "", "无鉴权")
	}
}

func (m *setupModel) stageCredential(mode, ref, source string) {
	m.discardTemporaryCredential()
	m.credentialChoice = false
	m.fields["api-key-env"] = ""
	m.credentialRef = ref
	m.credentialSource = source
	m.pendingCredential = mode
	m.pendingEndpoint = m.fields["model-base-url"]
	m.diagnostic = "已选择" + source
	m.showField(4)
}

func (m *setupModel) showCredentialInput(mode string) {
	m.pasteEpoch++
	m.credentialInput = mode
	m.credentialChoice = false
	m.input.Reset()
	m.input.EchoMode = textinput.EchoPassword
	m.input.EchoCharacter = '*'
	m.input.Prompt = "Key > "
	m.input.Placeholder = "输入 Key"
}

func (m *setupModel) clearCredentialInput() {
	m.credentialInput = ""
	m.input.Reset()
	m.showField(3)
}

// Validate against the temporary reference first. Neither a rejected form
// nor an abandoned form can mutate the system keyring.
func (m *setupModel) finishSetup() tea.Cmd {
	validate := m.validate
	if validate == nil {
		validate = runtimeSetupModel
	}
	result, err := validate(m.resultFields())
	if err != nil {
		m.diagnostic = err.Error()
		m.showField(1)
		return nil
	}
	if m.pendingCredential == "save" || m.pendingCredential == "delete" {
		endpoint := strings.TrimSpace(m.fields["model-base-url"])
		if endpoint != m.pendingEndpoint || result == nil {
			m.diagnostic = "地址已更改，请重新选择凭据"
			return nil
		}
		var secret string
		if m.pendingCredential == "save" {
			var ok bool
			secret, ok = core.LookupCredential(endpoint, m.credentialRef)
			if !ok {
				m.diagnostic = "临时凭据不可用，请重新输入"
				return nil
			}
		}
		ref, err := core.LocalCredential(endpoint, m.pendingCredential, secret)
		if err != nil {
			m.diagnostic = err.Error()
			if m.pendingCredential == "save" {
				m.pendingCredential = "temp"
				m.diagnostic += "。再次按 Enter 仅本次使用。"
			}
			return nil
		}
		m.discardTemporaryCredential()
		m.credentialRef = ref
		result.APIKeyEnv = ref
	}
	m.createdTemporaryRef = false
	m.pendingCredential = ""
	m.pendingEndpoint = ""
	m.result = result
	m.done = true
	return tea.Quit
}

func (m *setupModel) cancel() {
	m.pasteEpoch++
	m.invalidateRequest()
	m.discardTemporaryCredential()
	m.input.Reset()
	m.pendingCredential = ""
	m.pendingEndpoint = ""
}

func (m *setupModel) discardTemporaryCredential() {
	if m.createdTemporaryRef {
		core.ForgetTemporaryCredential(m.pendingEndpoint, m.credentialRef)
	}
	m.createdTemporaryRef = false
}
