package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"jig/session"
)

func TestCommandPaletteFilterCancelSelectionAndLatest(t *testing.T) {
	m := newSettingsComponentModel(&testBackend{})
	m.input.SetValue("unfinished draft")
	m.viewport = viewport.New(40, 4)
	m.viewport.SetContent(strings.Repeat("history row\n", 20))
	m.viewport.SetYOffset(0)
	h := newComponentHarness(t, m)
	h.resize(80, 24)
	h.tui().viewport.SetContent(strings.Repeat("history row\n", 20))

	// Ctrl+P opens the registered command palette, and its text field filters
	// the available commands without replacing the conversation draft.
	h.press(tea.KeyCtrlP)
	h.typeText("late")
	if !strings.Contains(h.view(), "/latest") || strings.Contains(h.view(), "/status") {
		t.Fatalf("palette filter did not narrow the command list:\n%s", h.view())
	}
	h.press(tea.KeyEsc)
	if !strings.Contains(h.view(), "unfinished draft") || strings.Contains(h.view(), "命令面板") {
		t.Fatalf("canceling the palette lost context:\n%s", h.view())
	}

	// Reopen and accept the single match. Selection replaces the input draft;
	// a second Enter executes /latest and moves history to its last row.
	h.press(tea.KeyCtrlP)
	h.typeText("late")
	h.press(tea.KeyEnter)
	if !strings.HasPrefix(h.tui().input.Value(), "/latest") {
		t.Fatalf("palette selection did not fill the input: %q", h.tui().input.Value())
	}
	if strings.Contains(h.view(), "unfinished draft") {
		t.Fatalf("palette selection did not replace the previous draft:\n%s", h.view())
	}
	h.press(tea.KeyEnter)
	if !h.tui().viewport.AtBottom() {
		t.Fatalf("/latest left history at offset %d", h.tui().viewport.YOffset)
	}
}

func TestCommandRegistryRejectsDuplicatePageAndCommandEntries(t *testing.T) {
	tests := []struct {
		name     string
		pages    []pageEntry
		commands []commandEntry
	}{
		{name: "page id", pages: []pageEntry{{id: pageHome}, {id: pageHome}}},
		{name: "shortcut", pages: []pageEntry{{id: pageHelp, shortcut: tea.KeyF1}, {id: pagePalette, shortcut: tea.KeyF1}}},
		{name: "command", commands: []commandEntry{{name: "/latest"}, {name: "/latest"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("duplicate registration did not panic")
				}
			}()
			_ = newRegistry(tc.pages, tc.commands)
		})
	}
}

func TestSessionInputDraftsAreIsolatedBySession(t *testing.T) {
	m := &model{}
	m.input = textinput.New()
	m.state.ID = "session-alpha"
	m.input.SetValue("inspect alpha")
	m.input.SetCursor(7)

	m.switchDraft("session-beta")
	if m.input.Value() != "" {
		t.Fatalf("new session inherited another draft: %q", m.input.Value())
	}
	m.state.ID = "session-beta"
	m.input.SetValue("verify beta")
	m.input.SetCursor(6)

	m.switchDraft("session-alpha")
	if m.input.Value() != "inspect alpha" || m.input.Position() != 7 {
		t.Fatalf("returning to alpha restored value/cursor %q/%d", m.input.Value(), m.input.Position())
	}
	m.state.ID = "session-alpha"
	m.switchDraft("session-beta")
	if m.input.Value() != "verify beta" || m.input.Position() != 6 {
		t.Fatalf("returning to beta restored value/cursor %q/%d", m.input.Value(), m.input.Position())
	}
	m.state.ID = "session-beta"

	m.input.Reset()
	m.switchDraft("session-gamma")
	m.state.ID = "session-gamma"
	m.switchDraft("session-beta")
	if m.input.Value() != "" {
		t.Fatalf("an emptied draft was not retired: %q", m.input.Value())
	}
}

func TestSessionListSelectionWrapsAndEmptySelectionIsStable(t *testing.T) {
	list := &sessionListModel{}
	list.move(1)
	if list.sessionIndex != 0 {
		t.Fatalf("empty list moved to %d", list.sessionIndex)
	}
	list.sessions = []session.SessionSummary{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	list.move(-1)
	if list.sessionIndex != 2 {
		t.Fatalf("move before first row selected %d", list.sessionIndex)
	}
	list.move(1)
	if list.sessionIndex != 0 {
		t.Fatalf("move after last row selected %d", list.sessionIndex)
	}
}

func TestRemovingLatestOnlyChangesRegistration(t *testing.T) {
	var remaining []commandEntry
	for _, entry := range builtins.commands {
		if entry.name != "/latest" {
			remaining = append(remaining, entry)
		}
	}
	previous := builtins
	builtins = newRegistry(previous.pages, remaining)
	t.Cleanup(func() { builtins = previous })
	m := newSettingsComponentModel(&testBackend{})
	h := newComponentHarness(t, m)
	h.typeText("/lat")
	if len(m.commandHint.items) != 0 || len(builtins.matches("最新", m.backend)) != 0 {
		t.Fatal("removed command still discoverable")
	}
	h.press(tea.KeyEnter)
	m.submit("/latest")
	if !strings.Contains(m.status, "未知命令") {
		t.Fatal("removed action still dispatched")
	}
	h.press(tea.KeyF1)
	if strings.Contains(strings.Join(m.pageContent(), "\n"), "/latest") {
		t.Fatal("help still lists removed command")
	}
	h.press(tea.KeyEsc)
	if cmd := m.submit("/run"); cmd == nil {
		t.Fatal("unrelated command stopped working")
	}
}

func TestFooterTracksRegisteredShortcuts(t *testing.T) {
	previous := builtins
	t.Cleanup(func() { builtins = previous })
	for _, key := range []tea.KeyType{0, tea.KeyCtrlG} {
		pages := append([]pageEntry(nil), previous.pages...)
		for i := range pages {
			if pages[i].id == pagePalette {
				if key == 0 {
					pages = append(pages[:i], pages[i+1:]...)
					break
				}
				pages[i].shortcut = key
			}
		}
		builtins = newRegistry(pages, previous.commands)
		for _, width := range []int{50, 120} {
			m := newSettingsComponentModel(&testBackend{})
			m.width = width
			hint := m.footerHint()
			m.page = pageHome
			h := newComponentHarness(t, m)
			h.press(tea.KeyCtrlP)
			if m.page == pagePalette {
				t.Fatal("old shortcut still opens palette")
			}
			if key != 0 {
				h.press(key)
				if m.page != pagePalette {
					t.Fatal("replacement shortcut did not open palette")
				}
			}
			if strings.Contains(hint, "Ctrl+P") || !strings.Contains(hint, "F1") || strings.Contains(hint, "Ctrl+G") != (key != 0) {
				t.Errorf("width=%d shortcut=%v: %s", width, key, hint)
			}
		}
	}
}

func TestDoubleEnterWhilePausedIssuesOneWrite(t *testing.T) {
	b := &testBackend{}
	m := newSettingsComponentModel(b)
	m.state.Status, m.state.Revision = "paused", 7
	h := newComponentHarness(t, m)
	first := h.press(tea.KeyEnter)
	if first == nil || h.press(tea.KeyEnter) != nil {
		t.Fatal("two Enter presses must issue exactly one resume")
	}
	result := first().(actionMsg)
	if b.advancedRevision != 7 || b.advancedID != m.state.ID {
		t.Fatal("resume lost ownership of the paused revision")
	}
	h.deliverAfter(time.Second, result)
	if m.state.Revision != 8 {
		t.Fatal("resume did not apply the confirmed revision")
	}
}
