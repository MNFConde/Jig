package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestSetupFieldBacktrackingKeepsTrimmedDraftAndFocus(t *testing.T) {
	form := newSetupModel(nil, "", nil)
	form.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	form.input.SetValue("  模型-A  ")
	form.input.SetCursor(2)
	form.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if form.step != 2 || form.fields["model"] != "模型-A" || !form.input.Focused() {
		t.Fatalf("first field transition: step=%d model=%q focused=%t", form.step, form.fields["model"], form.input.Focused())
	}
	form.input.SetValue("https://example.test/v1")
	form.Update(tea.KeyMsg{Type: tea.KeyEnter})
	form.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	if form.step != 2 || form.input.Value() != "https://example.test/v1" || !form.input.Focused() {
		t.Fatalf("back to endpoint: step=%d value=%q focused=%t", form.step, form.input.Value(), form.input.Focused())
	}
	form.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	if form.step != 1 || form.input.Value() != "模型-A" || !form.input.Focused() {
		t.Fatalf("back to model: step=%d value=%q focused=%t", form.step, form.input.Value(), form.input.Focused())
	}
}

func TestSetupDialogKeepsSelectedCJKModelWithinNarrowViewport(t *testing.T) {
	form := newSetupModel(nil, "", nil)
	form.modelPicker = true
	form.models = []string{"模型-候选-A", "模型-候选-B", "模型-候选-C", "模型-候选-D"}
	form.modelIndex = len(form.models) - 1

	lines, footer := form.dialogLines(8, 2)
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "› ") {
		t.Fatalf("selected model not retained in the visible rows: lines=%q footer=%q", lines, footer)
	}
	for _, line := range lines {
		if width := ansi.StringWidth(line); width > 8 {
			t.Errorf("model row exceeds dialog width: %d columns: %q", width, line)
		}
	}
}

func TestHistoryViewportPageKeysScrollAndReturnToLatest(t *testing.T) {
	m := &model{}
	m.viewport = viewport.New(32, 3)
	m.viewport.SetContent(strings.Join([]string{
		"row 1", "row 2", "row 3", "row 4", "row 5", "row 6", "row 7", "row 8", "row 9", "row 10",
	}, "\n"))
	m.viewport.GotoBottom()
	if !m.viewport.AtBottom() {
		t.Fatal("test setup did not start at the latest history row")
	}

	m.historyModel.scroll(tea.KeyMsg{Type: tea.KeyPgUp})
	if m.viewport.AtBottom() || m.viewport.YOffset >= 7 {
		t.Fatalf("PageUp did not move into earlier history: offset=%d", m.viewport.YOffset)
	}
	m.historyModel.scroll(tea.KeyMsg{Type: tea.KeyPgDown})
	if !m.viewport.AtBottom() {
		t.Fatalf("PageDown did not return to the latest history: offset=%d", m.viewport.YOffset)
	}
}

func TestRepeatedResizeKeepsWideDraftFocusedAndWithinTerminal(t *testing.T) {
	m := newSettingsComponentModel(&testBackend{})
	h := newComponentHarness(t, m)
	h.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("检查中文宽字符和粘贴内容"), Paste: true})
	h.tui().input.SetCursor(4)
	assertLayout := func(width int) {
		t.Helper()
		for _, line := range strings.Split(h.view(), "\n") {
			if got := ansi.StringWidth(line); got > width {
				t.Errorf("rendered line exceeds %d-column terminal: %d columns: %q", width, got, line)
			}
		}
	}
	assertInput := func() {
		t.Helper()
		if got := h.tui().input.Value(); got != "检查中文宽字符和粘贴内容" {
			t.Fatalf("resizing changed the pasted draft: %q", got)
		}
		if !h.tui().input.Focused() || h.tui().input.Position() != 4 {
			t.Fatalf("resizing changed input focus/cursor: focused=%t cursor=%d", h.tui().input.Focused(), h.tui().input.Position())
		}
	}
	h.resize(50, 10)
	assertInput()
	assertLayout(50)
	h.resize(120, 40)
	assertInput()
	assertLayout(120)
}

func TestCommandPaletteKeepsSelectionFocusAndInputVisibleAcrossResizes(t *testing.T) {
	m := newSettingsComponentModel(&testBackend{})
	h := newComponentHarness(t, m)
	h.typeText("conversation draft")
	h.tui().input.SetCursor(5)
	h.press(tea.KeyCtrlP)
	matches := builtins.matches(h.tui().modalInput.Value(), h.tui().backend)
	if len(matches) < 4 {
		t.Fatalf("expected enough commands to check selection scrolling; got %d", len(matches))
	}
	for range 3 {
		h.press(tea.KeyDown)
	}
	selected := matches[h.tui().modalScroll%len(matches)].name

	for _, size := range [][2]int{{50, 10}, {72, 16}, {50, 10}, {120, 32}} {
		h.resize(size[0], size[1])
		current := h.tui()
		view := h.view()
		if current.page != pagePalette || !current.modalInput.Focused() {
			t.Fatalf("resize %dx%d changed modal focus: page=%v focused=%t", size[0], size[1], current.page, current.modalInput.Focused())
		}
		currentMatches := builtins.matches(current.modalInput.Value(), current.backend)
		if current.modalInput.Value() != "" || currentMatches[current.modalScroll%len(currentMatches)].name != selected {
			t.Fatalf("resize %dx%d changed filter or selected command", size[0], size[1])
		}
		if !strings.Contains(view, "命令面板") || !strings.Contains(view, current.modalInput.View()) || !strings.Contains(view, selected) {
			t.Fatalf("resize %dx%d hid the palette input or selected item:\n%s", size[0], size[1], view)
		}
		if current.input.Value() != "conversation draft" || current.input.Position() != 5 {
			t.Fatalf("resize changed the underlying draft/cursor: %q/%d", current.input.Value(), current.input.Position())
		}
		lines := strings.Split(view, "\n")
		if len(lines) > size[1] {
			t.Errorf("palette exceeds terminal height after resize: got %d rows, want <= %d", len(lines), size[1])
		}
		for _, line := range lines {
			if width := ansi.StringWidth(line); width > size[0] {
				t.Errorf("palette line exceeds %d-column terminal: %d columns: %q", size[0], width, line)
			}
		}
	}
}
