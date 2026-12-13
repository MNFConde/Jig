package tui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"jig/core"
)

// Exercise the real command and root dispatch: an expired response must not
// select a model or trigger a second write, even after another form opens.
func TestSessionDiscoveryCredentialAndRequestOwnership(t *testing.T) {
	const marker = "local-form-sentinel"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+marker {
			http.Error(w, marker, 401)
			return
		}
		w.Write([]byte(`{"data":[{"id":"first"},{"id":"second"}]}`))
	}))
	defer server.Close()
	backend := newComponentSettingsBackend(RuntimeSettings{Supported: true})
	m := newSettingsComponentModel(backend)
	h := newComponentHarness(t, m)
	h.resize(50, 10)
	h.fire(m.submit("/settings model"))
	h.typeText("manual")
	h.press(tea.KeyEnter)
	h.typeText(server.URL)
	h.press(tea.KeyEnter)
	open := func() {
		h.press(tea.KeyCtrlK)
		if !strings.Contains(h.view(), "1 本次输入") {
			t.Fatal("missing credential choices")
		}
		h.typeText("1")
		if !strings.Contains(h.view(), "掩码") {
			t.Fatal("missing masked prompt")
		}
	}
	open()
	h.press(tea.KeyEnter)
	h.press(tea.KeyEsc)
	if m.runtimeModelSetup == nil || m.runtimeModelSetup.credentialInput != "" {
		t.Fatal("Esc closed more than one layer")
	}
	open()
	h.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(marker), Paste: true})
	if strings.Contains(h.view(), marker) || !strings.Contains(h.view(), "***") {
		t.Fatal("pasted credential not masked")
	}
	h.press(tea.KeyEnter)
	ref := m.runtimeModelSetup.credentialRef
	defer core.ForgetTemporaryCredential(server.URL, ref)
	first := h.press(tea.KeyCtrlT)
	if first == nil || !strings.Contains(h.view(), "正在测试连接") {
		t.Fatal("test did not start")
	}
	late := first()
	h.press(tea.KeyEsc)
	h.send(late)
	if m.runtimeModelSetup.modelPicker {
		t.Fatal("cancelled discovery opened picker")
	}
	h.fire(h.press(tea.KeyCtrlT))
	if !strings.Contains(h.view(), "first") {
		t.Fatal("authenticated model list missing")
	}
	h.press(tea.KeyUp)
	h.press(tea.KeyEnter)
	save := h.press(tea.KeyEnter)
	if save == nil || !strings.Contains(h.view(), "正在校验") {
		t.Fatal("missing save command")
	}
	if cmd := h.press(tea.KeyEnter); cmd != nil {
		t.Fatal("duplicate submission")
	}
	h.fire(save)
	h.send(late)
	if len(backend.written) != 1 || backend.written[0].Model != "second" || backend.written[0].APIKeyEnv != ref {
		t.Fatal("selection was not applied exactly once")
	}
	if m.runtimeModelSetup != nil || strings.Contains(h.view(), marker) {
		t.Fatal("form leaked after close")
	}
}

func TestCredentialPasteIsOwnedByOneField(t *testing.T) {
	m := configuredSetupModel("https://example.test/v1", nil)
	openCredentialChoices(m)
	pressSetupKey(m, "1")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlV})
	if cmd == nil {
		t.Fatal("missing paste command")
	}
	// A late clipboard reply from the previous masked field must not be
	// applied to a normal field or a second masked field on the same form.
	reply := credentialPasteMsg{owner: m, epoch: m.pasteEpoch, value: tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("sentinel")}}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(reply)
	if m.input.Value() != "" {
		t.Fatal("late paste reached plaintext field")
	}
	openCredentialChoices(m)
	pressSetupKey(m, "1")
	m.Update(reply)
	if m.input.Value() != "" {
		t.Fatal("late paste reached second masked field")
	}
	reply.epoch = m.pasteEpoch
	m.Update(reply)
	if m.input.Value() != "sentinel" || strings.Contains(m.View(), "sentinel") {
		t.Fatal("active paste not masked")
	}
}
