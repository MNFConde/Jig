package tui

import (
	"strings"
	"testing"

	"jig/session"
)

func TestRecoveryViewPrioritizesVerificationOverPauseAndClarification(t *testing.T) {
	m := model{ctx: t.Context(), backend: &testBackend{}, width: 80, height: 24, page: pageSessions, state: session.Session{ID: "s", Status: "paused"}, input: textinputModelForTest()}
	for _, clarify := range []*session.Clarification{nil, {Text: "question"}} {
		m.state.Clarification = clarify
		m.status = "状态读取失败"
		m.requireRefresh = true
		view := m.View()
		if !strings.Contains(view, "/status") || !strings.Contains(view, "状态读取失败") || strings.Contains(view, "按 Enter") || strings.Contains(view, "/continue") {
			t.Fatalf("verification obscured: %s", view)
		}
	}
	m.requireRefresh = false
	m.streamLost = true
	m.status = "事件流断开"
	view := m.View()
	if !strings.Contains(view, "事件流断开") || !strings.Contains(view, "/status") {
		t.Fatalf("disconnect obscured: %s", view)
	}
	m.openSession("next")
	if m.streamLost {
		t.Fatal("a different subscription inherited the outage")
	}
}
