package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"jig/session"
	"jig/workflow"
)

func TestCommandHintsCompleteWithoutSubmitting(t *testing.T) {
	input := textinput.New()
	input.Focus()
	m := &model{input: input, width: 30, height: 24, state: session.Session{ID: "s"}, definition: workflow.Definition{Nodes: []workflow.Node{{ID: "first"}, {ID: "last"}}, Edges: []workflow.Edge{{From: "first", To: "last"}}}}
	key := func(k tea.KeyMsg) { m.Update(k) }
	key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("中文 /s")})
	if len(m.commandHint.items) < 2 || !strings.Contains(m.View(), "/switch") {
		t.Fatalf("missing filtered commands: %#v", m.commandHint.items)
	}
	key(tea.KeyMsg{Type: tea.KeyDown})
	want := m.commandHint.items[1]
	key(tea.KeyMsg{Type: tea.KeyEnter})
	if m.input.Value() != "中文 "+want || len(m.commandHint.items) != 0 {
		t.Fatalf("completion changed draft incorrectly: %q", m.input.Value())
	}
	key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" /wo tail")})
	// Move the cursor into the partial word; completion retains its suffix.
	for range []rune(" tail") {
		key(tea.KeyMsg{Type: tea.KeyLeft})
	}
	key(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.HasSuffix(m.input.Value(), "/workflow tail") {
		t.Fatalf("completion lost surrounding text: %q", m.input.Value())
	}
}

func TestCommandHintsFocusEscapeAndNarrowLayout(t *testing.T) {
	input := textinput.New()
	input.Focus()
	m := &model{input: input, width: 20, height: 10, state: session.Session{ID: "s"}}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	for _, line := range strings.Split(m.View(), "\n") {
		if lipgloss.Width(line) > m.width {
			t.Fatalf("line exceeds terminal width: %q", line)
		}
	}
	if len(strings.Split(m.View(), "\n")) > m.height {
		t.Fatal("hints exceed terminal height")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.input.Value() != "/" || m.navFocused || len(m.commandHint.items) != 0 {
		t.Fatal("escape did not preserve draft")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("z")})
	if len(m.commandHint.items) != 0 {
		t.Fatal("unmatched input intercepted")
	}
	m.input.Reset()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	m.Update(tea.KeyMsg{Type: tea.KeyF1})
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.page == pageHelp || m.input.Value() != "/" {
		t.Fatal("modal did not take priority")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if !m.navFocused || m.navSelection != 1 {
		t.Fatal("hint intercepted navigation")
	}
}
