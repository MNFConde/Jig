package tui

import (
	"errors"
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

func TestRecoveryViewSwitchDoesNotLeakPreviousSession(t *testing.T) {
	for _, mismatch := range []bool{false, true} {
		b := &testBackend{readErr: errors.New("event read unavailable")}
		if mismatch {
			b.readErr = nil
			b.readState = session.Session{ID: "previous", Status: "ready"}
			b.readEvents = []session.Event{{Seq: 1, SessionID: "previous", Type: "message", Data: []byte(`{"text":"old conversation"}`)}}
		}
		m := model{ctx: t.Context(), backend: b, width: 120, height: 36, state: session.Session{ID: "previous", Status: "ready"}, input: textinputModelForTest(), log: []string{"old conversation"}}
		m.syncViewport()
		if !strings.Contains(m.View(), "old conversation") {
			t.Fatal("missing initial conversation")
		}
		m.Update(sessionLoadMessage(m.openSession("target")))
		if m.state.ID != "target" || strings.Contains(m.View(), "old conversation") || !strings.Contains(m.View(), "读取失败") {
			t.Errorf("switch mismatch=%t state=%s left stale content or hid error", mismatch, m.state.ID)
		}
		assertWritesBlocked(t, &m)
	}
}

func TestRecoveryViewDiagnosisShownOnceAndRetiredAfterRetry(t *testing.T) {
	state := session.Session{ID: "s", Status: "failed", Revision: 4}
	events := []session.Event{{SessionID: "s", Seq: 1, Type: "failure_diagnostic", Data: []byte(`{"code":"model_timeout"}`)}}
	b := &testBackend{failureResult: session.Failure{Session: state, Revision: 4, Status: "failed", Events: events, Recovery: []string{"retry"}}}
	m := model{ctx: t.Context(), backend: b, state: state, width: 120, height: 36, input: textinputModelForTest(), events: events, cursor: 1}
	for range 2 {
		m.Update(m.submit("/failure")())
	}
	view := m.View()
	if strings.Count(view, "model_timeout") != 1 || strings.Count(view, "可用：/retry") != 1 {
		t.Errorf("repeated diagnosis: %q", m.viewport.View())
	}
	m.Update(m.submit("/retry")())
	defer m.stopRefresh()
	view = m.View()
	if strings.Count(view, "model_timeout") != 1 || strings.Contains(view, "可用：/retry") {
		t.Error("obsolete retry hint retained or durable diagnosis lost")
	}
}

func TestRecoveryViewStreamLossOnlyWhileDisconnected(t *testing.T) {
	m := model{ctx: t.Context(), backend: &testBackend{}, state: session.Session{ID: "s"}, width: 120, height: 36, input: textinputModelForTest()}
	for range 3 {
		m.Update(streamMsg{sessionID: "s", item: StreamItem{Error: errors.New("offline")}})
	}
	if count := strings.Count(m.View(), "[流中断]"); count != 1 {
		t.Errorf("disconnect hints=%d", count)
	}
	m.Update(streamMsg{sessionID: "s", item: StreamItem{Ready: true}})
	defer m.stopRefresh()
	if strings.Contains(m.View(), "[流中断]") {
		t.Error("old outage still visible after reconnection")
	}
}

func TestRecoveryViewStreamSupersedesDiagnosis(t *testing.T) {
	state := session.Session{ID: "s", Status: "failed", Revision: 4}
	event := session.Event{SessionID: "s", Seq: 1, Type: "failure_diagnostic", Data: []byte(`{"code":"model_timeout"}`)}
	b := &testBackend{failureResult: session.Failure{Session: state, Revision: 4, Status: "failed", Events: []session.Event{event}, Recovery: []string{"retry"}}}
	m := model{ctx: t.Context(), backend: b, state: state, width: 120, height: 36, input: textinputModelForTest()}
	m.Update(m.submit("/failure")())
	if strings.Count(m.View(), "model_timeout") != 1 || m.cursor != 0 {
		t.Fatal("diagnosis should be visible without moving cursor")
	}
	m.Update(streamMsg{sessionID: "s", item: StreamItem{Event: &event}})
	defer m.stopRefresh()
	if strings.Count(m.View(), "model_timeout") != 1 || m.cursor != 1 {
		t.Fatal("event should replace diagnosis preview")
	}
	state.Status = "paused"
	state.Revision++
	m.Update(streamMsg{sessionID: "s", item: StreamItem{State: &state}})
	if strings.Contains(m.View(), "可用：/retry") || strings.Contains(m.View(), "可恢复操作：retry") || strings.Count(m.View(), "model_timeout") != 1 {
		t.Fatalf("obsolete diagnosis: %s", m.View())
	}
}
