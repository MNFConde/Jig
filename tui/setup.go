package tui

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"jig/workflow"
)

// SetupModel asks for a model configuration or an explicit offline selection.
// It accepts credential references only; secret values remain in the environment.
func SetupModel(ctx context.Context, initial map[string]string, diagnostic string, workDir string, validate func(map[string]string) (*workflow.ModelConfig, error)) (*workflow.ModelConfig, error) {
	m := newSetupModel(initial, diagnostic, validate)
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
	workDir    string
	fields     map[string]string
	input      textinput.Model
	step       int
	diagnostic string
	done       bool
	result     *workflow.ModelConfig
	validate   func(map[string]string) (*workflow.ModelConfig, error)
	inSession  bool
}

var setupNames = []string{"model", "model-base-url", "api-key-env", "model-timeout-ms"}
var setupLabels = []string{"模型名", "OpenAI 兼容服务地址", "凭据环境变量名（无鉴权留空）", "超时毫秒（留空为 30000）"}

func newSetupModel(initial map[string]string, diagnostic string, validate func(map[string]string) (*workflow.ModelConfig, error)) *setupModel {
	fields := make(map[string]string)
	for k, v := range initial {
		fields[k] = v
	}
	in := textinput.New()
	in.Focus()
	in.CharLimit = 1024
	return &setupModel{fields: fields, input: in, diagnostic: diagnostic, validate: validate}
}
func (m *setupModel) Init() tea.Cmd { return textinput.Blink }

func (m *setupModel) showField(step int) {
	m.step = step
	m.input.SetValue(m.fields[setupNames[step-1]])
	m.input.CursorEnd()
}

func (m *setupModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyMsg); ok {
		if key.Type == tea.KeyCtrlC {
			return m, tea.Quit
		}
		if key.Type == tea.KeyEsc {
			if m.step > 0 {
				m.step--
				if m.step > 0 {
					m.showField(m.step)
				}
				return m, nil
			}
			return m, tea.Quit
		}
		if m.step == 0 {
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
		if key.Type == tea.KeyShiftTab && m.step > 1 {
			m.fields[setupNames[m.step-1]] = strings.TrimSpace(m.input.Value())
			m.showField(m.step - 1)
			return m, nil
		}
		if key.Type == tea.KeyEnter {
			m.fields[setupNames[m.step-1]] = strings.TrimSpace(m.input.Value())
			if m.step < len(setupNames) {
				m.showField(m.step + 1)
				return m, nil
			}
			result, err := m.validate(m.fields)
			if err != nil {
				m.diagnostic = err.Error()
				m.showField(1)
				return m, nil
			}
			m.result = result
			m.done = true
			return m, tea.Quit
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}
func (m *setupModel) View() string {
	if m.inSession {
		if m.done {
			return "Jig · 模型配置\n正在校验并保存模型设置…\n"
		}
		return "Jig · 模型配置\n只填写凭据环境变量名\n\n" + m.diagnostic + "\n" +
			setupLabels[m.step-1] + "\n" + m.input.View() + "\nEnter 继续 · Shift+Tab 上一项 · Esc 取消\n"
	}
	title := "Jig · 模型配置\n工作目录 " + m.workDir + "\n内置工作流仅支持只读调查，不修改文件或执行命令；自定义工作流按其定义运行。\n\n" + m.diagnostic + "\n"
	if m.step == 0 {
		return title + "选择：r 配置 OpenAI 兼容服务 · d 离线演示（固定响应，非真实模型） · Esc 退出\n"
	}
	return title + setupLabels[m.step-1] + "\n" + m.input.View() + "\nEnter 继续 · Esc 返回\n"
}

// runtimeSetupModel parses the form. The local backend validates the runtime
// settings before applying them, as it does for JSON settings.
func runtimeSetupModel(fields map[string]string) (*workflow.ModelConfig, error) {
	timeout := workflow.DefaultTimeoutMS
	if raw := fields["model-timeout-ms"]; raw != "" {
		var err error
		timeout, err = strconv.Atoi(raw)
		if err != nil || timeout <= 0 || timeout > workflow.MaximumTimeoutMS {
			return nil, errors.New("model-timeout-ms 必须是 1 至 600000 的整数")
		}
	}
	return &workflow.ModelConfig{
		Model: fields["model"], BaseURL: fields["model-base-url"],
		APIKeyEnv: fields["api-key-env"], TimeoutMS: timeout,
	}, nil
}
