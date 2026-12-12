package tui

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jig/core"
	"jig/session"
)

func TestRecoveryRefreshErrorDoesNotImmediatelyRetry(t *testing.T) {
	b := &testBackend{readErr: errors.New("offline")}
	m := model{ctx: t.Context(), backend: b, state: session.Session{ID: "s", Revision: 3}, cursor: 7}
	_, next := m.Update(m.refresh()())
	if next != nil {
		// A delayed retry notification may be scheduled, but must not itself read.
		next()
	}
	if b.readCalls != 1 || m.cursor != 7 || m.state.Revision != 3 {
		t.Fatalf("failed refresh: reads=%d cursor=%d revision=%d status=%q", b.readCalls, m.cursor, m.state.Revision, m.status)
	}
}

func TestRecoveryFailureQueryErrorKeepsAdvanceBusy(t *testing.T) {
	b := &testBackend{failureErr: errors.New("offline")}
	m := model{ctx: t.Context(), backend: b, state: session.Session{ID: "s", Status: "ready", Revision: 3}}
	advance := m.submit("/run")
	if advance == nil {
		t.Fatal("first advance was rejected")
	}
	// Hold the completed write response until the concurrent read has failed.
	response := advance()
	m.Update(m.failure()())
	if b.failureID != "s" || b.advancedRevision != 3 {
		t.Fatalf("query session=%q advance revision=%d", b.failureID, b.advancedRevision)
	}
	if m.submit("/run") != nil {
		t.Fatalf("duplicate advance scheduled before first response: revision=%d status=%q", m.state.Revision, m.status)
	}
	m.Update(response)
	if m.state.Revision != 4 {
		t.Fatalf("advance response lost: %+v", m.state)
	}
}

func TestRecoveryHTTPAdvancePreservesFailureSnapshot(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/sessions/s/step" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"error":{"code":"execution_error","message":"failed"},"session":{"session_id":"s","status":"failed","revision":2}}`)
	}))
	defer server.Close()
	b, err := NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	state, err := b.Advance(t.Context(), "s", 1)
	apiErr, ok := errors.AsType[*httpAPIError](err)
	if !ok || apiErr.Code != "execution_error" || state.ID != "s" || state.Status != "failed" || state.Revision != 2 {
		t.Fatalf("advance returned state=%+v err=%v", state, err)
	}
}

func TestRecoveryRefreshBeforeStreamClearsTransientOutput(t *testing.T) {
	m := model{state: session.Session{ID: "s", Revision: 1}, cursor: 1}
	event := session.Event{Type: "completed", Seq: 2}
	frame := core.OutputFrame{Kind: "output_delta", OperationID: "o", NodeID: "review", Step: 1, Text: "partial"}
	m.Update(streamMsg{sessionID: "s", item: StreamItem{Output: &frame}})
	if m.partial.Len() == 0 {
		t.Fatal("missing transient frame")
	}
	m.Update(refreshMsg{sessionID: "s", state: session.Session{ID: "s", Status: "completed", Revision: 2}, events: []session.Event{event}, cursor: 2})
	m.Update(streamMsg{sessionID: "s", item: StreamItem{Event: &event}})
	if m.cursor != 2 || len(m.events) != 1 || m.state.Status != "completed" || m.partial.Len() != 0 || m.activeNode != "" || m.activeStep != 0 || strings.Contains(m.status, "生成中") {
		t.Fatalf("cursor=%d events=%d state=%s status=%q partial=%q node=%q step=%d", m.cursor, len(m.events), m.state.Status, m.status, m.partial.String(), m.activeNode, m.activeStep)
	}
}
