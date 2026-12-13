package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"jig/core"
	"jig/session"
	"jig/workflow"
)

func TestModalRestoresDraftAndReceivesStream(t *testing.T) {
	m := model{
		ctx: context.Background(), state: session.Session{ID: "session-a", Status: "ready"},
		input: textinputModelForTest(), page: pageWorkflow, width: 48, height: 12, workflowModel: workflowModel{workflowDraft: []byte("未保存的工作流草稿"), workflowDraftDirty: true},
	}
	m.input.SetValue("保留的中文输入")
	m.syncViewport()
	m.Update(tea.KeyMsg{Type: tea.KeyF1})
	if m.page != pageHelp {
		t.Fatal("F1 did not open help")
	}
	frame := core.OutputFrame{Kind: "output_delta", OperationID: "op", Text: "弹窗期间收到的消息"}
	m.Update(streamMsg{sessionID: "session-a", item: StreamItem{Output: &frame}})
	for _, line := range strings.Split(m.View(), "\n") {
		if lipgloss.Width(line) > m.width {
			t.Fatalf("dialog exceeds terminal width: %q (%d)", line, lipgloss.Width(line))
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.page != pageWorkflow || m.input.Value() != "保留的中文输入" || !m.workflowDraftDirty || string(m.workflowDraft) != "未保存的工作流草稿" {
		t.Fatalf("closing help lost context: page=%v input=%q draft=%q", m.page, m.input.Value(), m.workflowDraft)
	}
	if m.partial.String() != frame.Text {
		t.Fatalf("stream stopped while dialog was open: %q", m.partial.String())
	}
	m.setPage(pageHome)
	if !strings.Contains(m.View(), frame.Text) {
		t.Fatal("updated stream was not visible after returning to conversation")
	}
}

func TestSettingsModalKeyboardAndDraft(t *testing.T) {
	m := model{input: textinputModelForTest(), page: pageWorkflow, width: 38, height: 10}
	m.input.SetValue("中文草稿")
	m.setPage(pageSettings)
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if !m.modalScrollFocused || m.modalScroll != 1 {
		t.Fatal("settings content did not receive keyboard scroll")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/settings model")})
	if m.modalInput.Value() != "/settings model" || m.input.Value() != "中文草稿" {
		t.Fatal("settings input did not preserve the underlying draft")
	}
	view := m.View()
	if strings.Count(view, "\n")+1 > m.height || !strings.Contains(view, "设置") || !strings.Contains(view, "Esc") {
		t.Fatalf("narrow settings dialog is unusable: %s", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if lipgloss.Width(line) > m.width {
			t.Fatalf("settings exceeds terminal width: %q", line)
		}
	}
	m.runtimeModelSetup = newSetupModel(nil, "", func(map[string]string) (*workflow.ModelConfig, error) { return nil, nil })
	m.runtimeModelSetup.inSession = true
	m.runtimeModelSetup.showField(1)
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.runtimeModelSetup != nil || m.page != pageSettings {
		t.Fatal("cancelling the model form did not return to settings")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.page != pageWorkflow || m.input.Value() != "中文草稿" {
		t.Fatal("closing settings lost the original page or input")
	}
}
