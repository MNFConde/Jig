package tui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"jig/session"
)

func TestHTTPStreamInitialFailureAndShortConnections(t *testing.T) {
	var attempts atomic.Int32
	timestamps := make(chan time.Time, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != sessionPath("s")+"/events/stream" || r.URL.Query().Get("after") != "7" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		attempt := attempts.Add(1)
		timestamps <- time.Now()
		if attempt == 1 {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		switch attempt {
		case 2: // Connection closes immediately after headers.
		case 3:
			fmt.Fprint(w, ": heartbeat\n\nevent: transient\ndata: {\"kind\":\"output_delta\",\"operation_id\":\"x\",\"text\":\"draft\"}\n\n")
		case 4:
			fmt.Fprint(w, "id: 8\nevent: paused\ndata: {\"seq\":8,\"type\":\"paused\"}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			t.Errorf("unexpected attempt %d", attempt)
		}
	}))
	defer server.Close()
	b, err := NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	stream, cancel := b.Subscribe(t.Context(), "s", 7)
	defer cancel()
	for i := 1; i <= 3; i++ {
		if item := nextBackendItem(t, stream); item.Error == nil {
			t.Fatalf("missing interruption on attempt %d: %+v", i, item)
		}
		if item := nextBackendItem(t, stream); !item.Ready {
			t.Fatalf("missing connection after attempt %d: %+v", i, item)
		}
		if i == 2 {
			if item := nextBackendItem(t, stream); item.Output == nil || item.Output.Text != "draft" {
				t.Fatalf("missing output: %+v", item)
			}
		}
	}
	if item := nextBackendItem(t, stream); item.Event == nil || item.Event.Seq != 8 {
		t.Fatalf("lost event: %+v", item)
	}
	previous := <-timestamps
	for _, minimum := range []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second} {
		current := <-timestamps
		if elapsed := current.Sub(previous); elapsed < minimum {
			t.Fatalf("retry after %s, want at least %s", elapsed, minimum)
		}
		previous = current
	}
}

func TestStreamRecoveryReadsCommittedState(t *testing.T) {
	b := &testBackend{readState: session.Session{ID: "s", Revision: 3, Status: "paused"}, readCursor: 9}
	m := model{ctx: t.Context(), state: session.Session{ID: "s", Revision: 2}, cursor: 7, backend: b}
	m.Update(streamMsg{sessionID: "s", item: StreamItem{Error: fmt.Errorf("offline")}})
	if !m.streamLost || m.cursor != 7 || m.status == "" {
		t.Fatalf("lost=%t cursor=%d status=%q", m.streamLost, m.cursor, m.status)
	}
	_, cmd := m.Update(streamMsg{sessionID: "s", item: StreamItem{Ready: true}})
	if cmd == nil || m.streamLost {
		t.Fatal("missing recovery")
	}
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatal("expected stream continuation and state check")
	}
	m.Update(batch[1]())
	if b.readCalls != 1 || b.advancedID != "" || m.cursor != 9 || m.state != b.readState {
		t.Fatalf("reads=%d advance=%s cursor=%d state=%+v", b.readCalls, b.advancedID, m.cursor, m.state)
	}
}
