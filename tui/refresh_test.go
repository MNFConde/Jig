package tui

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"jig/session"
)

func TestRefreshHTTPFailurePausesUntilStatus(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/api/v1/sessions/s/events?after=7" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if calls.Add(1) <= 2 {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"session":{"session_id":"s","revision":4,"status":"paused"},"events":[{"seq":8,"type":"paused"},{"seq":9,"type":"message"}],"next_cursor":9}`)
	}))
	defer server.Close()
	backend, err := NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	m := model{ctx: t.Context(), backend: backend, state: session.Session{ID: "s", Revision: 3}, cursor: 7}
	for i := range 2 {
		cmd := m.submit("/status")
		if cmd == nil || m.submit("/status") != nil || m.refreshAfterEvent() != nil {
			t.Fatal("expected one shared read")
		}
		_, next := m.Update(cmd())
		if next != nil || m.refreshAfterEvent() != nil || calls.Load() != int32(i+1) || !strings.Contains(m.status, "/status") || m.cursor != 7 || m.state.Revision != 3 {
			t.Fatalf("failure %d: requests=%d cursor=%d status=%q", i, calls.Load(), m.cursor, m.status)
		}
	}
	m.Update(m.submit("/status")())
	for _, event := range m.events {
		m.Update(streamMsg{sessionID: "s", item: StreamItem{Event: &event}})
	}
	if calls.Load() != 3 || m.cursor != 9 || len(m.events) != 2 || m.events[0].Seq != 8 || m.events[1].Seq != 9 || m.state.Revision != 4 || m.refreshState.paused {
		t.Fatalf("requests=%d cursor=%d events=%+v state=%+v", calls.Load(), m.cursor, m.events, m.state)
	}
}

func TestRefreshCoalescesAndChecksAfterWriteOrReconnect(t *testing.T) {
	for _, trigger := range []string{"write", "reconnect"} {
		t.Run(trigger, func(t *testing.T) {
			b := &testBackend{readState: session.Session{ID: "s", Revision: 1}, readCursor: 7}
			m := model{ctx: t.Context(), backend: b, state: session.Session{ID: "s", Revision: 1}, cursor: 7}
			older := m.refresh()()
			for range 3 {
				if m.refreshAfterEvent() != nil {
					t.Fatal("started concurrent read")
				}
			}
			switch trigger {
			case "write":
				m.writeEpoch++
				if m.refresh() != nil {
					t.Fatal("concurrent post-write read")
				}
			case "reconnect":
				if m.refreshAfterReconnect() != nil {
					t.Fatal("concurrent reconnect read")
				}
			}
			b.readState.Revision = 2
			_, next := m.Update(older)
			if next == nil || b.readCalls != 1 {
				t.Fatal("lost fresh check")
			}
			_, next = m.Update(next())
			if next != nil || b.readCalls != 2 || m.state.Revision != 2 {
				t.Fatalf("reads=%d state=%+v", b.readCalls, m.state)
			}
		})
	}
}

type blockingRefreshBackend struct {
	*testBackend
	started chan struct{}
}

func (b blockingRefreshBackend) ReadEventBatch(ctx context.Context, _ string, _ int64) (session.Session, []session.Event, int64, error) {
	close(b.started)
	<-ctx.Done()
	return session.Session{}, nil, 0, ctx.Err()
}

func TestRefreshStopsWhenLeavingSession(t *testing.T) {
	for _, leave := range []string{"switch", "exit"} {
		t.Run(leave, func(t *testing.T) {
			b := blockingRefreshBackend{&testBackend{}, make(chan struct{})}
			m := model{ctx: t.Context(), backend: b, state: session.Session{ID: "s"}}
			read := m.refresh()
			response := make(chan tea.Msg, 1)
			go func() { response <- read() }()
			<-b.started
			if leave == "switch" {
				m.loadSession("other", false)
			} else {
				m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
			}
			select {
			case msg := <-response:
				if msg.(refreshMsg).err != context.Canceled {
					t.Fatal("read not canceled")
				}
				if leave == "switch" {
					if _, next := m.Update(msg); next != nil || m.refreshState.paused {
						t.Fatal("old read affected new session")
					}
				}
			case <-time.After(2 * time.Second):
				t.Fatal("read still running")
			}
		})
	}
}

func TestRefreshInconsistentSnapshotCannotUnlockWrites(t *testing.T) {
	for _, tc := range []struct {
		name             string
		id               string
		revision, cursor int64
	}{
		{"session", "other", 4, 7},
		{"revision", "s", 2, 7},
		{"cursor", "s", 4, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &testBackend{readState: session.Session{ID: tc.id, Revision: tc.revision}, readCursor: tc.cursor}
			m := model{ctx: t.Context(), backend: b, state: session.Session{ID: "s", Revision: 3}, cursor: 7, requireRefresh: true}
			_, next := m.Update(m.submit("/status")())
			if next != nil || !m.requireRefresh || !strings.Contains(m.status, "/status") || m.state.Revision != 3 || m.cursor != 7 || b.readCalls != 1 {
				t.Fatalf("reads=%d state=%+v cursor=%d requireRefresh=%t status=%q", b.readCalls, m.state, m.cursor, m.requireRefresh, m.status)
			}
			if m.submit("/run") != nil {
				t.Fatal("unverified snapshot unlocked writes")
			}
		})
	}
}
