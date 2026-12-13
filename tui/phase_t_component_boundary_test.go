package tui

import (
	"reflect"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"jig/session"
)

// Drive the root router. A second fixture keeps slices and maps independent even
// when a handler edits their backing storage in place. Status and layout may refresh.
func TestComponentOperationsStayWithinTheirOwnedState(t *testing.T) {
	fixture := func() *model {
		m := newSettingsComponentModel(&testBackend{})
		m.runtimeSettings.Values = map[string]RuntimeValue{"model": {Value: "prior"}}
		m.sessions = []session.SessionSummary{{ID: "prior"}}
		m.workflowDraft = []byte("prior draft")
		m.events = []session.Event{{Seq: 4, Type: "message"}}
		m.input.SetValue("保留草稿")
		m.input.SetCursor(2)
		return m
	}
	for _, tc := range []struct {
		owner string
		msg   tea.Msg
	}{
		{"settings", runtimeSettingsMsg{settings: RuntimeSettings{Scope: "updated"}}},
		{"sessions", sessionsMsg{action: "first", page: session.SessionPage{Items: []session.SessionSummary{{ID: "new"}}}}},
		{"workflow", workflowDraftMsg{raw: []byte("{}"), source: "edited.json"}},
		{"history", tea.KeyMsg{Type: tea.KeyPgUp}},
	} {
		t.Run(tc.owner, func(t *testing.T) {
			before, after := fixture(), fixture()
			newComponentHarness(t, after).send(tc.msg)
			for _, field := range []struct {
				name      string
				want, got any
			}{
				{"settings", before.settingsModel, after.settingsModel},
				{"sessions", before.sessionListModel, after.sessionListModel},
				{"workflow", before.workflowModel, after.workflowModel},
				{"dialog", before.dialogModel, after.dialogModel},
				{"events", before.events, after.events},
				{"session", before.state, after.state},
			} {
				changed := !reflect.DeepEqual(field.want, field.got)
				if changed != (field.name == tc.owner) {
					t.Errorf("after %T: %s changed=%v", tc.msg, field.name, changed)
				}
			}
			if after.input.Value() != before.input.Value() || after.input.Position() != 2 || !after.input.Focused() || after.page != before.page {
				t.Fatal("background operation disturbed the active input or page")
			}
		})
	}
}
