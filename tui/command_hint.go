package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// commandSource is the boundary for future sources such as loaded Skills.
// Stage 9 supplies only built-in commands; completion never executes a source.
type commandSource func() []string

var builtinCommandSource commandSource = func() []string {
	return []string{"/run", "/continue", "/task", "/add", "/new", "/switch", "/open", "/retry", "/confirm", "/sessions", "/find", "/workflow", "/settings", "/history", "/status", "/failure", "/help", "/demo", "/model"}
}

type commandHint struct {
	items                []string
	selected, start, end int
}

func (m *model) refreshCommandHint() {
	m.commandHint = commandHint{}
	value := []rune(m.input.Value())
	pos := min(m.input.Position(), len(value))
	start := pos
	for start > 0 && value[start-1] != ' ' {
		start--
	}
	if start >= pos || value[start] != '/' {
		return
	}
	end := pos
	for end < len(value) && value[end] != ' ' {
		end++
	}
	prefix := string(value[start:pos])
	for _, candidate := range builtinCommandSource() {
		if strings.HasPrefix(candidate, prefix) {
			m.commandHint.items = append(m.commandHint.items, candidate)
		}
	}
	m.commandHint.start, m.commandHint.end = start, end
}

func (m *model) commandHintKey(key tea.KeyMsg) bool {
	hint := &m.commandHint
	if len(hint.items) == 0 || m.loading || len(m.commandHintLines()) == 0 {
		return false
	}
	switch key.Type {
	case tea.KeyEsc:
		*hint = commandHint{}
	case tea.KeyUp:
		hint.selected = (hint.selected + len(hint.items) - 1) % len(hint.items)
	case tea.KeyDown:
		hint.selected = (hint.selected + 1) % len(hint.items)
	case tea.KeyEnter:
		value := []rune(m.input.Value())
		completion := []rune(hint.items[hint.selected])
		start, end := hint.start, hint.end
		result := append(append(append([]rune{}, value[:start]...), completion...), value[end:]...)
		m.input.SetValue(string(result))
		m.input.SetCursor(start + len(completion))
		*hint = commandHint{}
	default:
		return false
	}
	return true
}

func (m *model) commandHintLines() []string {
	if m.navFocused || m.loading || len(m.commandHint.items) == 0 || m.height <= 0 {
		return nil
	}
	graphRows := 0
	if m.showGraph() {
		graphRows = 1 // graphView truncates to the remaining space.
	}
	count := min(3, len(m.commandHint.items), max(0, m.height-m.baseFixedRows()-graphRows-1))
	if count == 0 {
		return nil
	}
	start := max(0, min(m.commandHint.selected-count+1, len(m.commandHint.items)-count))
	lines := make([]string, 0, count)
	for i := start; i < start+count; i++ {
		marker := "  "
		if i == m.commandHint.selected {
			marker = "› "
		}
		lines = append(lines, mutedStyle.Render(fitText(marker+m.commandHint.items[i], m.width)))
	}
	return lines
}
