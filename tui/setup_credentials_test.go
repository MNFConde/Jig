package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zalando/go-keyring"
	"jig/core"
)

func TestSetupTemporaryKeyIsMaskedAndForgottenOnCancel(t *testing.T) {
	keyring.MockInit()
	const secret = "temporary-sensitive-sentinel"
	const endpoint = "https://model.example.test/v1"
	m := configuredSetupModel(endpoint, nil)

	openCredentialChoices(m)
	pressSetupKey(m, "1")
	if m.credentialInput != "temp" {
		t.Fatal("temporary credential input did not open")
	}
	m.input.SetValue(secret)
	if strings.Contains(m.View(), secret) || !strings.Contains(m.View(), "*") {
		t.Fatalf("Key was not masked: %s", m.View())
	}
	pressSetupEnter(m)
	ref := m.credentialRef
	if ref == "" || strings.Contains(m.View(), secret) {
		t.Fatalf("credential reference was not staged safely: %s", m.View())
	}
	if value, ok := core.LookupCredential(endpoint, ref); !ok || value != secret {
		t.Fatal("temporary Key was not available for the explicitly selected connection test")
	}
	m.cancel()
	if _, ok := core.LookupCredential(endpoint, ref); ok {
		t.Fatal("cancel left a temporary Key in process memory")
	}
}

func TestSetupSavedKeyChangesOnlyOnFinalConfirmationAndCanBeReused(t *testing.T) {
	keyring.MockInit()
	const endpoint = "https://saved.example.test/v1"
	const oldSecret = "old-key-sentinel"
	const newSecret = "new-key-sentinel"
	oldRef, err := core.LocalCredential(endpoint, "save", oldSecret)
	if err != nil {
		t.Fatal(err)
	}
	m := configuredSetupModel(endpoint, map[string]string{
		"model": "existing-model", "model-base-url": endpoint, "api-key-env": oldRef,
	})

	openCredentialChoices(m)
	pressSetupKey(m, "2")
	m.input.SetValue(newSecret)
	if strings.Contains(m.View(), newSecret) {
		t.Fatalf("Key was echoed before confirmation: %s", m.View())
	}
	pressSetupEnter(m)
	storedRef, err := core.LocalCredential(endpoint, "load", "")
	if err != nil || storedRef != oldRef {
		t.Fatalf("system Key changed before final confirmation: ref=%q err=%v", storedRef, err)
	}
	if value, ok := core.LookupCredential(endpoint, storedRef); !ok || value != oldSecret {
		t.Fatal("original system Key changed before final confirmation")
	}
	pressSetupEnter(m)
	if !m.done || m.result == nil || m.result.APIKeyEnv != oldRef || strings.Contains(m.View(), newSecret) {
		t.Fatalf("saved Key did not become the confirmed model reference: done=%v result=%+v", m.done, m.result)
	}
	if value, ok := core.LookupCredential(endpoint, m.result.APIKeyEnv); !ok || value != newSecret {
		t.Fatal("new system Key was not stored after confirmation")
	}
	if _, ok := core.LookupCredential(endpoint, m.credentialRef); !ok {
		t.Fatal("saved credential was not available for reuse")
	}
}

func TestSetupLoadAndDeleteAreConfirmedWithoutEnvironmentFallback(t *testing.T) {
	keyring.MockInit()
	const endpoint = "https://delete.example.test/v1"
	const secret = "stored-key-sentinel"
	ref, err := core.LocalCredential(endpoint, "save", secret)
	if err != nil {
		t.Fatal(err)
	}

	load := configuredSetupModel(endpoint, nil)
	openCredentialChoices(load)
	pressSetupKey(load, "3")
	if load.credentialRef != ref || load.step != 4 {
		t.Fatalf("saved credential was not staged for reuse: ref=%q step=%d", load.credentialRef, load.step)
	}
	if stored, err := core.LocalCredential(endpoint, "load", ""); err != nil || stored != ref {
		t.Fatal("loading a saved Key changed system storage")
	}
	pressSetupEnter(load)
	if !load.done || load.result.APIKeyEnv != ref {
		t.Fatalf("loaded credential was not confirmed: %+v", load.result)
	}

	deletion := configuredSetupModel(endpoint, map[string]string{
		"model": "existing-model", "model-base-url": endpoint, "api-key-env": ref,
	})
	openCredentialChoices(deletion)
	pressSetupKey(deletion, "4")
	if _, err := core.LocalCredential(endpoint, "load", ""); err != nil {
		t.Fatal("delete took effect before final confirmation")
	}
	pressSetupEnter(deletion)
	if !deletion.done || deletion.result.APIKeyEnv != "" {
		t.Fatalf("delete did not explicitly clear the selected local reference: %+v", deletion.result)
	}
	if _, err := core.LocalCredential(endpoint, "load", ""); err == nil {
		t.Fatal("final confirmation did not delete the system credential")
	}
}

func TestSetupCredentialStorageFailureKeepsFormOpenForTemporaryUse(t *testing.T) {
	const secret = "failure-key-sentinel"
	const endpoint = "https://failure.example.test/v1"
	keyring.MockInitWithError(errors.New(secret))
	defer keyring.MockInit()
	m := configuredSetupModel(endpoint, nil)
	openCredentialChoices(m)
	pressSetupKey(m, "2")
	m.input.SetValue(secret)
	pressSetupEnter(m)
	pressSetupEnter(m)
	if m.done || m.pendingCredential != "temp" || !strings.Contains(m.diagnostic, "本次") || strings.Contains(m.View(), secret) {
		t.Fatalf("failed save did not preserve temporary-use fallback: done=%v pending=%q view=%s", m.done, m.pendingCredential, m.View())
	}
	pressSetupEnter(m)
	if !m.done || m.result == nil || !strings.HasPrefix(m.result.APIKeyEnv, localCredentialPrefix) {
		t.Fatalf("explicit temporary fallback could not be confirmed: done=%v result=%+v", m.done, m.result)
	}
}

func TestSetupConnectListsModelsPreservesManualCorrectionAndDropsStaleResults(t *testing.T) {
	const secret = "discovery-key-sentinel"
	const endpoint = "https://discovery.example.test/v1"
	m := configuredSetupModel(endpoint, map[string]string{"model": "manual-model"})
	ref, err := core.LocalCredential(endpoint, "temp", secret)
	if err != nil {
		t.Fatal(err)
	}
	defer core.ForgetTemporaryCredential(endpoint, ref)
	m.credentialRef = ref
	m.credentialSource = "本次运行"
	m.showField(3)
	cmd := m.testModels()
	if cmd == nil {
		t.Fatal("explicit connection test did not start")
	}
	if m.requestID == 0 || !m.modelLoading {
		t.Fatal("connection test was not represented as an in-flight read")
	}
	_ = cmd // Network behavior and credential resolution are covered by core tests.
	message := setupModelsMsg{form: m, requestID: m.requestID, models: []string{"model-a", "model-b"}}
	m.applyModelListResult(message)
	if !m.testOK || !m.modelPicker || !strings.Contains(m.View(), "model-a") || !strings.Contains(m.View(), "model-b") || strings.Contains(m.View(), secret) {
		t.Fatalf("model list was not safely shown: %s", m.View())
	}
	pressSetupKey(m, "down")
	pressSetupEnter(m)
	if m.fields["model"] != "model-b" {
		t.Fatalf("model selection was not applied: %q", m.fields["model"])
	}
	m.showField(1)
	m.input.SetValue("corrected-model")
	m.storeCurrentField()
	if m.fields["model"] != "corrected-model" {
		t.Fatal("manual model correction was unavailable after list selection")
	}

	oldForm := configuredSetupModel(endpoint, nil)
	oldCmd := oldForm.testModels()
	oldMessage := setupModelsMsg{form: oldForm, requestID: oldForm.requestID, models: []string{"late-model"}}
	_ = oldCmd
	newForm := configuredSetupModel(endpoint, nil)
	newForm.fields["model"] = "new-form-model"
	_, _ = newForm.Update(oldMessage)
	if newForm.modelPicker || newForm.modelLoading || newForm.fields["model"] != "new-form-model" {
		t.Fatal("late model-list response leaked into a newer form")
	}
}

func TestSetupConnectionFailureKeepsFieldsAndDoesNotEchoProviderBody(t *testing.T) {
	const secret = "provider-body-sensitive-sentinel"
	const endpoint = "https://failed-discovery.example.test/v1"
	ref, err := core.LocalCredential(endpoint, "temp", secret)
	if err != nil {
		t.Fatal(err)
	}
	defer core.ForgetTemporaryCredential(endpoint, ref)
	m := configuredSetupModel(endpoint, map[string]string{"model": "keep-manual"})
	m.credentialRef = ref
	cmd := m.testModels()
	_ = cmd
	m.applyModelListResult(setupModelsMsg{form: m, requestID: m.requestID, err: errors.New(secret)})
	if m.testOK || m.modelPicker || m.fields["model"] != "keep-manual" || strings.Contains(m.View(), secret) {
		t.Fatalf("failed connection test lost fields or exposed provider text: %s", m.View())
	}
}

func configuredSetupModel(endpoint string, initial map[string]string) *setupModel {
	fields := map[string]string{
		"model": "example-model", "model-base-url": endpoint, "model-timeout-ms": "",
	}
	for key, value := range initial {
		fields[key] = value
	}
	m := newSetupModel(fields, "", core.ValidateLocalModel)
	m.showField(3)
	return m
}

func openCredentialChoices(m *setupModel) {
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
}

func pressSetupKey(m *setupModel, value string) {
	var key tea.KeyMsg
	switch value {
	case "down":
		key.Type = tea.KeyDown
	case "up":
		key.Type = tea.KeyUp
	default:
		key.Type = tea.KeyRunes
		key.Runes = []rune(value)
	}
	_, _ = m.Update(key)
}

func pressSetupEnter(m *setupModel) {
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
}
