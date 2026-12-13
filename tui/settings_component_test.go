package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestSettingsModalMessageContractBeforeComponentMigration(t *testing.T) {
	backend := newComponentSettingsBackend(RuntimeSettings{
		Scope: "本地进程", Supported: true,
		Values: map[string]RuntimeValue{
			"model":            {Value: "old-model", Source: "JIG_MODEL"},
			"model-base-url":   {Value: "http://127.0.0.1:1234/v1", Source: "JIG_MODEL_BASE_URL"},
			"api-key-env":      {Value: "JIG_MODEL_KEY", Source: "JIG_API_KEY_ENV"},
			"model-timeout-ms": {Value: "45000", Source: "JIG_MODEL_TIMEOUT_MS"},
		},
	})
	m := newSettingsComponentModel(backend)
	m.input.SetValue("保留的中文草稿")
	h := newComponentHarness(t, m)
	h.resize(80, 24)

	// The first three model messages reproduce the existing navigation path:
	// Tab focuses navigation, 3 opens Settings, and the first batched command
	// reads the effective settings snapshot.
	h.press(tea.KeyTab)
	open := h.typeTextCommand("3")
	h.fireFirstBatch(open)
	if backend.readCalls != 1 || !strings.Contains(h.view(), "本地进程") || !strings.Contains(h.view(), "old-model") {
		t.Fatalf("opening Settings did not read and render the local snapshot: calls=%d\n%s", backend.readCalls, h.view())
	}

	// The settings input rejects non-settings commands and keeps the original
	// page draft available behind the modal.
	h.typeText("/elsewhere")
	h.press(tea.KeyEnter)
	if !strings.Contains(h.view(), "设置窗口请输入 /settings 命令") || h.tui().input.Value() != "保留的中文草稿" {
		t.Fatalf("invalid input or page draft changed unexpectedly:\n%s", h.view())
	}
	if backend.readCalls != 1 || len(backend.written) != 0 {
		t.Fatalf("invalid input made a backend call: reads=%d writes=%d", backend.readCalls, len(backend.written))
	}

	// Opening the model form, retaining untouched optional fields, saving, and
	// returning to the original page are the settings page's migration contract.
	h.typeText("/settings model")
	h.press(tea.KeyEnter)
	if !strings.Contains(h.view(), "模型名") || !strings.Contains(h.view(), "old-model") {
		t.Fatalf("model form did not start with the effective model: %s", h.view())
	}
	h.press(tea.KeyCtrlU)
	h.typeText("next-model")
	h.press(tea.KeyEnter)
	h.press(tea.KeyEnter) // retain the existing service address
	h.press(tea.KeyEnter) // retain the credential environment variable name
	save := h.press(tea.KeyEnter)
	if save == nil {
		t.Fatal("submitting the model form did not start an update")
	}
	h.fire(save)

	if len(backend.written) != 1 || backend.written[0] == nil {
		t.Fatalf("model form wrote %d updates", len(backend.written))
	}
	got := backend.written[0]
	if got.Model != "next-model" || got.APIKeyEnv != "JIG_MODEL_KEY" || got.TimeoutMS != 45000 {
		t.Fatalf("model form lost edited or retained settings: %+v", got)
	}
	if !strings.Contains(h.view(), "模型设置已保存") || !strings.Contains(h.view(), "保留的中文草稿") || strings.Contains(h.view(), "设置窗口") {
		t.Fatalf("successful save did not return to the original page with its draft:\n%s", h.view())
	}
}

func (h *componentHarness) typeTextCommand(text string) tea.Cmd {
	h.t.Helper()
	return h.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
}

func TestSettingsReopenBeforeFirstReadReturns(t *testing.T) {
	b := newComponentSettingsBackend(RuntimeSettings{Scope: "old"})
	m := newSettingsComponentModel(b)
	h := newComponentHarness(t, m)
	start := h.clock.now
	late := m.submit("/settings")()
	h.press(tea.KeyEsc)
	b.settings.Scope = "current"
	current := m.submit("/settings")()
	h.deliverAfter(250*time.Millisecond, current)
	h.deliverAfter(750*time.Millisecond, late)
	if !h.clock.now.Equal(start.Add(time.Second)) || b.readCalls != 2 || m.runtimeSettings.Scope != "current" || m.runtimeSettingsLoading {
		t.Fatalf("reopening settings did not isolate reads: %v", m.runtimeSettings)
	}
}
