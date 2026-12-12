package tui

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"jig/session"
)

type uncertainBackend struct {
	*testBackend
	attempts int
	err      error
}

func (b *uncertainBackend) Advance(_ context.Context, id string, rev int64) (session.Session, error) {
	b.attempts++
	b.advancedID, b.advancedRevision = id, rev
	return session.Session{}, b.err
}

func assertWritesBlocked(t *testing.T, m *model) {
	t.Helper()
	for _, input := range []string{"/run", "/continue", "/task inspect", "hello", "/add inspect", "/retry", "/confirm build {}"} {
		if m.submit(input) != nil {
			t.Fatalf("accepted %q while blocked: state=%+v", input, m.state)
		}
	}
}

func TestRecoveryUnknownWriteNeedsEventsAndCurrentDiagnosis(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"timeout", context.DeadlineExceeded},
		{"lost_response", errors.New("connection lost")},
		{"server_error", &httpAPIError{Status: http.StatusInternalServerError, Code: "execution_error", Message: "sensitive"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &uncertainBackend{testBackend: &testBackend{readErr: errors.New("offline")}, err: tc.err}
			m := model{ctx: t.Context(), backend: b, state: session.Session{ID: "s", Revision: 3, Status: "ready"}, cursor: 6}
			_, read := m.Update(m.submit("/run")())
			if read == nil || !strings.Contains(m.status, "结果未知") || strings.Contains(m.status, "sensitive") {
				t.Fatalf("write status: %q", m.status)
			}
			assertWritesBlocked(t, &m)
			_, next := m.Update(read())
			if next != nil || !strings.Contains(m.status, "/status") || m.state.Revision != 3 || m.cursor != 6 {
				t.Fatalf("failed check: %s rev=%d cursor=%d", m.status, m.state.Revision, m.cursor)
			}
			assertWritesBlocked(t, &m)

			b.readErr = nil
			b.readState = session.Session{ID: "s", Revision: 4, Status: "pending_confirmation"}
			b.readEvents = []session.Event{{Seq: 7, Type: "pending_confirmation"}}
			b.readCursor = 7
			b.failureErr = errors.New("offline")
			_, diag := m.Update(m.submit("/status")())
			if diag == nil || len(m.events) != 1 || m.cursor != 7 || m.state.Revision != 4 {
				t.Fatalf("event check: %+v cursor=%d", m.state, m.cursor)
			}
			assertWritesBlocked(t, &m)
			m.Update(diag())
			if !strings.Contains(m.status, "/failure") {
				t.Fatalf("missing retry hint: %q", m.status)
			}
			assertWritesBlocked(t, &m)
			b.failureErr = nil
			b.failureResult = session.Failure{Session: b.readState, Revision: 4, Status: "pending_confirmation", Recovery: []string{"confirm"}}
			m.Update(m.submit("/failure")())
			if m.submit("/retry") != nil || m.submit("/continue") != nil {
				t.Fatal("recovery not offered by backend was accepted")
			}
			confirm := m.submit("/confirm build {}")
			if confirm == nil {
				t.Fatalf("confirmation unavailable: %s", m.status)
			}
			confirm()
			if b.confirmRevision != 4 || b.attempts != 1 || b.advancedRevision != 3 || b.readCalls != 2 {
				t.Fatalf("confirm revision=%d writes=%d advance revision=%d reads=%d", b.confirmRevision, b.attempts, b.advancedRevision, b.readCalls)
			}
		})
	}
}

func TestRecoveryLateDiagnosisCannotUndoRetry(t *testing.T) {
	for _, failedRead := range []bool{false, true} {
		state := session.Session{ID: "s", Status: "failed", Revision: 3}
		b := &testBackend{failureResult: session.Failure{Session: state, Status: "failed", Revision: 3, Recovery: []string{"retry"}}}
		m := model{ctx: t.Context(), backend: b, state: state, generation: 5}
		m.Update(m.failure()())
		if failedRead {
			b.failureErr = errors.New("offline")
		}
		late := m.failure()()
		m.Update(m.submit("/retry")())
		before := m.status
		m.Update(late)
		if m.status != before || len(m.diagnosis.Recovery) != 0 || m.state.Revision != 4 || m.state.Status != "paused" || m.submit("/retry") != nil {
			t.Fatalf("stale diagnosis: %q options=%v state=%+v", m.status, m.diagnosis.Recovery, m.state)
		}
		m.stopRefresh()
	}
}

func TestRecoveryReopenedSessionTracksPendingWrite(t *testing.T) {
	for _, via := range []string{"history", "switch", "failed_switch"} {
		t.Run(via, func(t *testing.T) {
			b := &testBackend{readState: session.Session{ID: "s", Revision: 4, Status: "paused"}}
			m := model{ctx: t.Context(), backend: b, state: session.Session{ID: "s", Revision: 3, Status: "ready"}, input: textinputModelForTest()}
			response := m.submit("/run")()
			switch via {
			case "history":
				m.submit("/history")
				m.Update(loadedMsg{generation: m.generation, state: m.state})
			case "switch":
				m.openSession("other")
				m.Update(loadedMsg{generation: m.generation, state: session.Session{ID: "other", Status: "ready"}})
				if m.inFlight {
					t.Fatal("unrelated session blocked")
				}
				m.openSession("s")
				m.Update(loadedMsg{generation: m.generation, state: session.Session{ID: "s", Status: "ready", Revision: 3}})
			case "failed_switch":
				m.openSession("other")
				m.Update(loadedMsg{generation: m.generation, err: errors.New("offline")})
			}
			assertWritesBlocked(t, &m)
			_, check := m.Update(response)
			if check == nil || m.state.Revision != 3 {
				t.Fatalf("stale view response applied: %+v", m.state)
			}
			assertWritesBlocked(t, &m)
			m.Update(check())
			if m.state.Revision != 4 || m.submit("/continue") == nil {
				t.Fatalf("verified session still blocked: %+v %s", m.state, m.status)
			}
		})
	}
}

func TestRecoveryReadBeforeWriteResponseCannotSettleUnknownResult(t *testing.T) {
	state := session.Session{ID: "s", Revision: 3, Status: "ready"}
	b := &uncertainBackend{testBackend: &testBackend{readState: state}, err: context.DeadlineExceeded}
	m := model{ctx: t.Context(), backend: b, state: state}
	write := m.submit("/run")
	oldRead := m.submit("/status")()
	oldDiagnosis := m.submit("/failure")()
	_, concurrent := m.Update(write())
	if concurrent != nil {
		t.Fatal("did not merge overlapping reads")
	}
	m.Update(oldDiagnosis)
	_, fresh := m.Update(oldRead)
	assertWritesBlocked(t, &m)
	if fresh == nil {
		t.Fatal("read initiated before write response settled the operation")
	}
	b.readState = session.Session{ID: "s", Revision: 4, Status: "completed"}
	m.Update(fresh())
	if m.requireRefresh || m.state.Status != "completed" || b.attempts != 1 || b.readCalls != 2 {
		t.Fatalf("state=%+v attempts=%d reads=%d", m.state, b.attempts, b.readCalls)
	}
	assertWritesBlocked(t, &m)
}

func TestRecoveryMismatchRequiresFreshDiagnosis(t *testing.T) {
	state := session.Session{ID: "s", Status: "failed", Revision: 4}
	b := &testBackend{readState: state, failureResult: session.Failure{Session: state, Status: "failed", Revision: 3, Recovery: []string{"retry"}}}
	m := model{ctx: t.Context(), backend: b, state: state}
	m.Update(m.failure()())
	if !strings.Contains(m.status, "/status") || len(m.diagnosis.Recovery) > 0 {
		t.Fatalf("mismatched diagnosis: %s", m.status)
	}
	assertWritesBlocked(t, &m)
	b.failureResult.Revision = 4
	_, diagnose := m.Update(m.submit("/status")())
	m.Update(diagnose())
	if m.submit("/retry") == nil {
		t.Fatal("matching diagnosis did not enable retry")
	}
}

func TestRecoveryWriteFinishesDuringHistoryReload(t *testing.T) {
	b := &testBackend{readState: session.Session{ID: "s", Revision: 4, Status: "paused"}}
	m := model{ctx: t.Context(), backend: b, state: session.Session{ID: "s", Revision: 3, Status: "ready"}, input: textinputModelForTest()}
	response := m.submit("/run")()
	m.submit("/history")
	m.Update(response)
	_, next := m.Update(loadedMsg{generation: m.generation, state: m.state})
	if next == nil || !m.requireRefresh || m.inFlight {
		t.Fatal("overlapping history read did not trigger verification")
	}
	assertWritesBlocked(t, &m)
}
