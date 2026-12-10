package tui

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"jig/core"
	"jig/session"
	"jig/workflow"

	tea "github.com/charmbracelet/bubbletea"
)

func TestRuntimeSetupModelTimeoutAndFields(t *testing.T) {
	fields := map[string]string{"model": "example", "model-base-url": "https://example.test/v1", "api-key-env": "EXAMPLE_KEY"}
	model, err := runtimeSetupModel(fields)
	if err != nil || model.TimeoutMS != workflow.DefaultTimeoutMS || model.Model != fields["model"] || model.APIKeyEnv != fields["api-key-env"] {
		t.Fatalf("default model=%+v err=%v", model, err)
	}
	for _, timeout := range []string{"0", "-1", "600001", "abc"} {
		fields["model-timeout-ms"] = timeout
		if _, err := runtimeSetupModel(fields); err == nil {
			t.Fatalf("accepted timeout %q", timeout)
		}
	}
	fields["model-timeout-ms"] = "1200"
	model, err = runtimeSetupModel(fields)
	if err != nil || model.TimeoutMS != 1200 || model.BaseURL != fields["model-base-url"] {
		t.Fatalf("configured model=%+v err=%v", model, err)
	}
}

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

func TestResumedDemoCanConfigureModelAndCreateSession(t *testing.T) {
	ctx := t.Context()
	service, err := core.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	dir := t.TempDir()
	demo, err := service.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	backend := NewLocalBackend(service, RuntimeSettings{}, validateTestRuntimeModel)
	m := model{ctx: ctx, backend: backend, state: demo, workDir: dir, requireModelChoice: true}
	if cmd := m.submit("/new"); cmd != nil || !strings.Contains(m.status, "/settings model") {
		t.Fatalf("new session should require a model choice, status = %q", m.status)
	}
	update := m.submit(`/settings model {"model":"real-model","base_url":"http://127.0.0.1:1234/v1"}`)
	if update == nil {
		t.Fatalf("model configuration could not read current settings: %s", m.status)
	}
	_, update = m.Update(update())
	if update == nil {
		t.Fatalf("model configuration could not apply settings: %s", m.status)
	}
	_, _ = m.Update(update())
	create := m.submit("/new")
	if create == nil {
		t.Fatalf("new session still blocked after configuration: %s", m.status)
	}
	bound := create().(loadedMsg)
	if bound.err != nil || bound.definition.Model == nil || bound.definition.Model.Model != "real-model" {
		t.Fatalf("new session binding = %+v, err = %v", bound.definition.Model, bound.err)
	}
	original, err := service.Workflow(ctx, demo.ID)
	if err != nil || original.Model != nil || original.Version != demo.WorkflowVersion {
		t.Fatalf("original demo binding = %+v, err = %v", original.Model, err)
	}
}

func TestRemoteModelSetupShowsServerConfigurationPath(t *testing.T) {
	m := model{backend: &HTTPBackend{}}
	if cmd := m.submit("/settings model"); cmd != nil || m.runtimeModelSetup != nil || !strings.Contains(m.status, "服务端入口调整") {
		t.Fatalf("remote TUI offered a local model change: %q", m.status)
	}
}
