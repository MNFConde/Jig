package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"jig/session"
)

func TestSessionEntryAndSubscriptionOwnership(t *testing.T) {
	backend := &testBackend{readState: session.Session{ID: "stored", Status: "ready"}}
	m := newSessionModel(t.Context(), backend, "/work", "stored", RunOptions{RequireModelChoice: true})
	if m.newSession || !m.loading || !m.requireModelChoice || !m.input.Focused() {
		t.Fatal("restore entry state")
	}
	h := newComponentHarness(t, m)
	h.resize(80, 24)
	batch := m.Init()().(tea.BatchMsg)
	h.fire(batch[1])
	if m.loading || m.state.ID != "stored" || backend.statusID != "stored" {
		t.Fatalf("resume failed: %s", m.status)
	}
	m.status = "正常"
	h.send(streamClosedMsg{sessionID: "different", generation: m.generation})
	if m.status != "正常" {
		t.Fatal("unrelated closure changed current status")
	}
	h.send(streamClosedMsg{sessionID: m.state.ID, generation: m.generation})
	if !strings.Contains(m.status, "订阅已关闭") {
		t.Fatal("closure hidden")
	}
	h.press(tea.KeyCtrlC)
}

func TestSessionSearchExhaustionFailureAndRecovery(t *testing.T) {
	b := &sessionListTestBackend{testBackend: &testBackend{}, pages: map[string]session.SessionPage{
		"": {NextCursor: "page2"}, "page2": {NextCursor: "page2"},
	}}
	m := newSessionModel(t.Context(), b, "", "", RunOptions{PreferOfflineDemo: true})
	if !m.demoAllowed || !m.newSession {
		t.Fatal("explicit offline choice lost")
	}
	m.loading = false
	h := newComponentHarness(t, m)
	check := func(action, query, want string) {
		t.Helper()
		h.fire(m.loadSessions(action, query))
		if m.sessionBusy || !strings.Contains(m.status, want) {
			t.Fatalf("action %s: %s", action, m.status)
		}
	}
	check("find", "unknown", "游标重复")
	if len(b.cursors) != 2 {
		t.Fatal("cyclic cursor retried")
	}
	b.pages["page2"] = session.SessionPage{}
	check("find", "unknown", "没有匹配")
	check("find", "", "用法")
	check("prev", "", "第一页")
	check("next", "", "末尾")
	b.listErr = errors.New("connection interrupted")
	check("find", "unknown", "读取失败")
	b.listErr = nil
	b.pages[""] = session.SessionPage{Items: []session.SessionSummary{{ID: "stored"}}}
	check("first", "", "本页 1 条")
	if len(m.sessions) != 1 || m.sessions[0].ID != "stored" {
		t.Fatal("search retry failed")
	}
}
