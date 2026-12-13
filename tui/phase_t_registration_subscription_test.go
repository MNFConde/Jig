package tui

import (
	"context"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"jig/session"
)

type phaseTRegistryBackend struct {
	*testBackend
	stream        chan StreamItem
	subscriptions int
}

func (b *phaseTRegistryBackend) Subscribe(context.Context, string, int64) (<-chan StreamItem, func()) {
	b.subscriptions++
	return b.stream, func() {}
}

func TestRegisteringAndRemovingCommandKeepsSharedSubscription(t *testing.T) {
	previous := builtins
	t.Cleanup(func() { builtins = previous })
	backend := &phaseTRegistryBackend{testBackend: &testBackend{}, stream: make(chan StreamItem, 1)}
	m := newSettingsComponentModel(backend)
	m.state.ID, m.generation = "stream-session", 1
	watch := m.watch()
	commands := append(append([]commandEntry(nil), previous.commands...), commandEntry{
		name: "/probe", label: "注册探针", run: func(m *model, _ string, _ []string) tea.Cmd { m.status = "probe ran"; return nil },
	})
	builtins = newRegistry(previous.pages, commands)
	m.input.SetValue("/")
	m.input.CursorEnd()
	m.refreshCommandHint()
	m.page = pageHelp
	help := strings.Join(m.pageContent(), "\n")
	m.page = pageHome
	if !slices.Contains(m.commandHint.items, "/probe") || !strings.Contains(help, "/probe") {
		t.Fatal("registered command did not appear in candidates and help")
	}
	m.submit("/probe")
	if m.status != "probe ran" {
		t.Fatal("registered command did not dispatch")
	}
	builtins = newRegistry(previous.pages, previous.commands)
	m.input.SetValue("/")
	m.input.CursorEnd()
	m.refreshCommandHint()
	m.page = pageHelp
	if slices.Contains(m.commandHint.items, "/probe") || strings.Contains(strings.Join(m.pageContent(), "\n"), "/probe") {
		t.Fatal("removed command remained in candidates or help")
	}
	m.page = pageHome
	m.submit("/probe")
	if !strings.Contains(m.status, "未知命令") || backend.subscriptions != 1 {
		t.Fatalf("removed command dispatched or changed subscriptions: status=%q subscriptions=%d", m.status, backend.subscriptions)
	}
	backend.stream <- StreamItem{Event: &session.Event{Seq: 1, Type: "message", SessionID: "stream-session"}}
	if msg := watch(); msg == nil {
		t.Fatal("active subscription produced no message")
	} else {
		m.Update(msg)
	}
	if m.cursor != 1 || backend.subscriptions != 1 {
		t.Fatalf("existing subscription stopped after removal: cursor=%d subscriptions=%d", m.cursor, backend.subscriptions)
	}
}
