package tui

import (
	"context"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"jig/workflow"
)

// componentHarness drives a Bubble Tea model one message at a time. Commands
// are captured rather than started implicitly so tests decide exactly when an
// async result returns.
type componentHarness struct {
	t        *testing.T
	model    tea.Model
	messages []tea.Msg
	commands []tea.Cmd
	clock    testClock
}

func newComponentHarness(t *testing.T, model tea.Model) *componentHarness {
	t.Helper()
	return &componentHarness{
		t: t, model: model,
		clock: testClock{now: time.Date(2026, time.December, 13, 0, 0, 0, 0, time.UTC)},
	}
}

func (h *componentHarness) send(msg tea.Msg) tea.Cmd {
	h.t.Helper()
	h.messages = append(h.messages, msg)
	updated, cmd := h.model.Update(msg)
	if updated == nil {
		h.t.Fatalf("Update(%T) returned a nil model", msg)
	}
	h.model = updated
	h.commands = append(h.commands, cmd)
	return cmd
}

func (h *componentHarness) key(key tea.KeyMsg) tea.Cmd { return h.send(key) }

func (h *componentHarness) typeText(text string) {
	h.t.Helper()
	h.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
}

func (h *componentHarness) press(key tea.KeyType) tea.Cmd {
	return h.key(tea.KeyMsg{Type: key})
}

func (h *componentHarness) resize(width, height int) {
	h.send(tea.WindowSizeMsg{Width: width, Height: height})
}

func (h *componentHarness) tui() *model {
	h.t.Helper()
	m, ok := h.model.(*model)
	if !ok {
		h.t.Fatalf("model type = %T, want *tui.model", h.model)
	}
	return m
}

func (h *componentHarness) view() string { return h.model.View() }

// fire runs one command and sends its result back through Update. This makes
// backend responses deterministic without involving Bubble Tea's event loop.
func (h *componentHarness) fire(cmd tea.Cmd) tea.Msg {
	h.t.Helper()
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if msg == nil {
		return nil
	}
	h.send(msg)
	return msg
}

// fireFirstBatch runs the first command in a batch, preserving the chosen
// message order while leaving animation and focus commands dormant.
func (h *componentHarness) fireFirstBatch(cmd tea.Cmd) tea.Msg {
	h.t.Helper()
	if cmd == nil {
		return nil
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		h.send(msg)
		return msg
	}
	if len(batch) == 0 {
		return nil
	}
	return h.fire(batch[0])
}

// deliverAfter controls response order without starting wall-clock timers.
func (h *componentHarness) deliverAfter(after time.Duration, msg tea.Msg) {
	h.t.Helper()
	h.clock.now = h.clock.now.Add(after)
	h.send(msg)
}

type testClock struct{ now time.Time }

type componentSettingsBackend struct {
	*testBackend
	settings  RuntimeSettings
	readErr   error
	writeErr  error
	readCalls int
	written   []*workflow.ModelConfig
}

func newComponentSettingsBackend(settings RuntimeSettings) *componentSettingsBackend {
	return &componentSettingsBackend{testBackend: &testBackend{}, settings: cloneRuntimeSettings(settings)}
}

func (b *componentSettingsBackend) RuntimeSettings(context.Context) (RuntimeSettings, error) {
	b.readCalls++
	if b.readErr != nil {
		return RuntimeSettings{}, b.readErr
	}
	return cloneRuntimeSettings(b.settings), nil
}

func (b *componentSettingsBackend) SetRuntimeModel(_ context.Context, selected *workflow.ModelConfig) error {
	if selected == nil {
		b.written = append(b.written, nil)
	} else {
		copy := *selected
		b.written = append(b.written, &copy)
	}
	if b.writeErr != nil {
		return b.writeErr
	}
	if selected == nil {
		b.settings.Values["model"] = RuntimeValue{Source: "TUI"}
		b.settings.Values["model-base-url"] = RuntimeValue{Source: "TUI"}
		b.settings.Values["api-key-env"] = RuntimeValue{Source: "TUI"}
		b.settings.Values["model-timeout-ms"] = RuntimeValue{Value: "30000", Source: "default"}
		return nil
	}
	if b.settings.Values == nil {
		b.settings.Values = make(map[string]RuntimeValue)
	}
	b.settings.Values["model"] = RuntimeValue{Value: selected.Model, Source: "TUI"}
	b.settings.Values["model-base-url"] = RuntimeValue{Value: selected.BaseURL, Source: "TUI"}
	b.settings.Values["api-key-env"] = RuntimeValue{Value: selected.APIKeyEnv, Source: "TUI"}
	b.settings.Values["model-timeout-ms"] = RuntimeValue{Value: "30000", Source: "TUI"}
	return nil
}

func newSettingsComponentModel(backend Backend) *model {
	m := &model{}
	m.ctx = context.Background()
	m.backend = backend
	m.input = textinput.New()
	m.input.Placeholder = "输入问题或任务"
	m.input.Prompt = "> "
	m.input.Focus()
	m.width, m.height = 80, 24
	m.state.ID = "settings-test-session"
	m.state.Status = "ready"
	m.syncViewport()
	return m
}
