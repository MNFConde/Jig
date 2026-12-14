package model

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/jigwire"
)

func TestJigRouting(t *testing.T) {
	p := jigPanel{}
	t.Setenv("JIG_HOST_STATE", "/unavailable")
	for _, line := range []string{"/jig", "/jig status", "/jig\tstart 中文", "/jig unknown"} {
		if !p.enabled(line) {
			t.Fatal(line)
		}
	}
	for _, line := range []string{"", "/jigsaw", "hello /jig", "/Jig"} {
		if p.enabled(line) {
			t.Fatal(line)
		}
	}
	cmd := p.submit("/jig start secret", "/")
	esc := tea.KeyPressMsg{Code: tea.KeyEscape}
	if !p.handle(esc) || !p.busy || !p.handle(cmd()) || !strings.Contains(p.text, "local Unix") {
		t.Fatal(p)
	}
	if !p.handle(esc) || p.text != "" || p.handle(esc) {
		t.Fatal("focus lost")
	}
	if err := os.Unsetenv("JIG_HOST_STATE"); err != nil || p.enabled("/jig") {
		t.Fatal("integration enabled")
	}
}

func TestJigMalformed(t *testing.T) {
	for _, args := range []string{"", "start", "status ../escape", "cancel", "resume a", "continue " + strings.Repeat("a", 32) + " extra", "answer " + strings.Repeat("a", 32) + " id"} {
		if got := jigCommand(&jigwire.Client{}, "/jig "+args, ""); got != jigHelp {
			t.Fatal(got)
		}
	}
	s := jigStatus{Verification: "bad\x1b[2J\n/jig answer", Pending: []string{"agent:1:work"}}
	p := jigPanel{text: s.render("中文")}
	if strings.Contains(p.text, "\x1b") || !strings.Contains(p.text, "confirm/retry") {
		t.Fatal(p.text)
	}
	if !p.handle(tea.KeyPressMsg{Code: tea.KeyDown}) || p.view(20, 5) == "" {
		t.Fatal(p)
	}
}

func TestJigSlashShortcut(t *testing.T) {
	t.Setenv("JIG_HOST_STATE", "/private")
	if jigSlashShortcut() {
		t.Fatal("slash intercepted before command")
	}
	if err := os.Unsetenv("JIG_HOST_STATE"); err != nil || !jigSlashShortcut() {
		t.Fatal("lost native shortcut")
	}
}
