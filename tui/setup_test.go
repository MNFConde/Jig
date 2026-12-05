package tui

import (
	"errors"
	"jig/session"
	"jig/workflow"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestSetupRequiresChoiceAndAllowsCorrection(t *testing.T) {
	t.Setenv("JIG_TEST_SETUP_KEY", "secret-value")
	m := newSetupModel(nil, "", func(fields map[string]string) (*workflow.ModelConfig, error) {
		if fields["api-key-env"] == "MISSING_JIG_TEST_KEY" {
			return nil, errors.New("credential missing")
		}
		return &workflow.ModelConfig{APIKeyEnv: fields["api-key-env"], TimeoutMS: 30000}, nil
	})
	if m.done || !strings.Contains(m.View(), "离线演示") {
		t.Fatal("choice not presented")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	enter := func(value string) { m.input.SetValue(value); m.Update(tea.KeyMsg{Type: tea.KeyEnter}) }
	enter("example")
	enter("https://example.com/v1")
	enter("MISSING_JIG_TEST_KEY")
	enter("")
	if m.done || !strings.Contains(m.diagnostic, "credential") || strings.Contains(m.View(), "secret-value") {
		t.Fatalf("missing credential not reported safely: %s", m.View())
	}
	enter("example")
	enter("https://example.com/v1")
	enter("JIG_TEST_SETUP_KEY")
	enter("")
	if !m.done || m.result == nil || m.result.APIKeyEnv != "JIG_TEST_SETUP_KEY" || m.result.TimeoutMS != 30000 {
		t.Fatalf("correction failed: %#v", m.result)
	}
}

func TestSetupOfflineIsExplicit(t *testing.T) {
	m := newSetupModel(nil, "", nil)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if !m.done || m.result != nil {
		t.Fatal("offline choice failed")
	}
}

func TestNewFixedWorkflowRequiresExplicitDemo(t *testing.T) {
	b := &testBackend{}
	m := model{backend: b, state: session.Session{ID: "s"}, newSession: true, input: textinputModelForTest()}
	if cmd := m.submit("hello"); cmd != nil || b.appendedText != "" {
		t.Fatal("fixed response was used without selection")
	}
	m.submit("/demo")
	if !m.demoAllowed || m.submit("hello") == nil {
		t.Fatal("explicit selection did not permit interaction")
	}
}

func TestOfflineChoiceDoesNotSilentlyUseCustomModel(t *testing.T) {
	m := model{backend: &testBackend{}, state: session.Session{ID: "s"}, newSession: true, demoAllowed: true, definition: workflow.Definition{Model: &workflow.ModelConfig{Model: "custom"}}, input: textinputModelForTest()}
	if m.submit("hello") != nil {
		t.Fatal("custom model used without confirmation")
	}
	m.submit("/model")
	if m.submit("hello") == nil {
		t.Fatal("model confirmation did not permit interaction")
	}
}
