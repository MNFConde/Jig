package model

import (
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/jigwire"
	"github.com/charmbracelet/x/ansi"
)

type jigResult string
type jigPanel struct {
	local, busy bool
	text        string
	offset      int
}

func (m *UI) EnableLocalJig() { m.jig.local = true }
func (p *jigPanel) enabled(value string) bool {
	f := strings.Fields(value)
	return !jigSlashShortcut() && len(f) > 0 && f[0] == "/jig"
}
func (p *jigPanel) submit(value, dir string) tea.Cmd {
	p.text = "Jig connecting…"
	p.busy = true
	local, state := p.local, os.Getenv("JIG_HOST_STATE")
	return func() tea.Msg {
		if !local {
			return jigResult("Jig requires a local Unix workspace")
		}
		c, err := jigwire.Connect(state, dir)
		if err != nil {
			return jigResult("Jig unavailable · " + err.Error())
		}
		return jigResult(jigCommand(c, value, dir))
	}
}
func (p *jigPanel) handle(msg tea.Msg) bool {
	if result, ok := msg.(jigResult); ok {
		p.text, p.busy, p.offset = string(result), false, 0
		return true
	}
	if p.text == "" {
		return false
	}
	switch k := msg.(type) {
	case tea.KeyPressMsg:
		switch k.String() {
		case "esc":
			if !p.busy {
				p.text = ""
				p.offset = 0
			}
		case "down":
			p.offset++
		case "up":
			p.offset = max(0, p.offset-1)
		}
		return true
	case tea.MouseMsg, tea.PasteMsg, tea.KeyReleaseMsg:
		return true
	}
	return false
}
func (p *jigPanel) view(w, h int) string {
	lines := strings.Split(ansi.Hardwrap(p.text, max(1, w-1), true), "\n")
	rows := max(1, h-2)
	start := min(p.offset, max(0, len(lines)-rows))
	return strings.Join(lines[start:min(start+rows, len(lines))], "\n") + "\n" + ansi.Truncate("↑↓ Scroll   Esc Close", max(1, w-1), "")
}

func jigSlashShortcut() bool {
	_, configured := os.LookupEnv("JIG_HOST_STATE")
	return !configured
}
