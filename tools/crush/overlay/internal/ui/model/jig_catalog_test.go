package model

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

func TestJigCatalogDraftAndSelection(t *testing.T) {
	u := newTestUI()
	u.com.Workspace = jigWorkspace{}
	u.textarea.SetValue("保留聊天草稿")
	u.EnableLocalJig()
	u.openJig("/jig define")
	c := u.jig.catalog
	version := "sha256:1234567890abcdef"
	read := jigCatalogResult{seq: c.seq, op: "read", base: version, draft: strings.Repeat(" \n", 120) + "{}"}
	c.receive(read)
	if c.editor.Value() != read.draft {
		t.Fatal("editor truncated input")
	}
	c.editor.SetValue("bad draft")
	c.HandleMsg(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	c.receive(jigCatalogResult{seq: c.seq, op: "publish", err: errors.New("failed")})
	if c.editor.Value() != "bad draft" || !strings.Contains(c.note, "失败") {
		t.Fatal(c.note)
	}
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEsc})
	u.dialog.CloseDialog(c.ID())
	u.openJig("/jig define")
	c.receive(read)
	if c.ready {
		t.Fatal("accepted stale read")
	}
	read.seq = c.seq
	c.receive(read)
	if c.editor.Value() != "bad draft" {
		t.Fatal("lost draft")
	}
	u.dialog.CloseDialog(c.ID())
	u.openJig("/jig select")
	c.receive(jigCatalogResult{seq: c.seq, op: "list", Workflows: []jigDefinition{{Version: version}}})
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	if _, ok := c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}).(dialog.ActionClose); !ok || u.jig.selected() != version || !strings.Contains(u.jigHint(), "1234567890") {
		t.Fatal("selection failed")
	}
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyUp})
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	if u.jig.selected() != "" || u.textarea.Value() != "保留聊天草稿" {
		t.Fatal("clear selection changed chat")
	}
}
