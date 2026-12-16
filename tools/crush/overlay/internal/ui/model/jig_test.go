package model

import (
	"image"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

type jigWorkspace struct{ workspace.Workspace }

func (jigWorkspace) WorkingDir() string { return "/tmp/demo" }
func testJig(t *testing.T, theme string) *jigPanel {
	t.Helper()
	s, err := styles.LoadTheme(theme)
	if err != nil {
		t.Fatal(err)
	}
	p := &jigPanel{loaded: true, local: true}
	p.init(&common.Common{Styles: &s, Workspace: jigWorkspace{}})
	return p
}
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
	if err := os.Unsetenv("JIG_HOST_STATE"); err != nil || p.enabled("/jig") {
		t.Fatal("integration enabled")
	}
	id := strings.Repeat("a", 32)
	for _, args := range []string{"", "start", "status ../escape", "cancel", "resume a", "continue " + id + " extra", "answer " + id + " id"} {
		if _, ok := parseJig("/jig " + args); ok {
			t.Fatal(args)
		}
	}
	for _, args := range []string{"start 中文", "status " + id, "answer " + id + " p yes please"} {
		if _, ok := parseJig("/jig " + args); !ok {
			t.Fatal(args)
		}
	}
}
func TestJigDialog(t *testing.T) {
	for _, theme := range []string{"rose-pine", "rose-pine-dawn"} {
		p := testJig(t, theme)
		p.status = jigStatus{ID: "a", Task: "中文工作流", Step: 1, Steps: []string{"检查", "汇总"}, Node: "work", Prompt: &jigPrompt{ID: "1", Kind: "approval", Text: "Replace once " + strings.Repeat("中文", 34)}}
		for _, size := range []image.Point{{46, 18}, {130, 42}} {
			scr := uv.NewScreenBuffer(size.X, size.Y)
			p.Draw(scr, scr.Bounds())
			v := ansi.Strip(scr.String())
			for _, token := range []string{"╭", "╯", "Jig Workflow", "├─", "│  └─", "1/2", "Allow once", "esc"} {
				if !strings.Contains(v, token) {
					t.Fatalf("missing %s in %s", token, v)
				}
			}
		}
		if p.activate() != nil || p.busy {
			t.Fatal("implicit approval")
		}
		p.moveChoice(true)
		s := p.status
		s.Prompt = &jigPrompt{ID: "2", Kind: "approval"}
		p.receive(jigResult{status: s})
		if p.choice != 0 || p.activate() != nil {
			t.Fatal("stale selection")
		}
		p.busy = true
		if _, ok := p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape}).(dialog.ActionClose); !ok {
			t.Fatal("cannot close while busy")
		}
	}
}
func TestJigIsolation(t *testing.T) {
	p := testJig(t, "rose-pine")
	p.seq = 3
	p.receive(jigResult{seq: 2, status: jigStatus{ID: "stale"}})
	if p.status.ID != "" {
		t.Fatal("stale response")
	}
	p.status = jigStatus{ID: "first", Prompt: &jigPrompt{ID: "a", Kind: "question"}}
	p.setMode("answer")
	p.input.SetValue("draft")
	p.receive(jigResult{seq: 3, status: jigStatus{ID: "second", Prompt: &jigPrompt{ID: "b", Kind: "question"}}})
	if p.input.Value() != "" {
		t.Fatal("draft crossed sessions")
	}
	if strings.ContainsAny(jigClean("bad\x1b[2J\ncommand\u202e"), "\x1b\n\u202e") {
		t.Fatal("control sequence")
	}
}
