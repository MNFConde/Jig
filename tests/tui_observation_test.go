package tests

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jig/core"
	"jig/tui"
	"jig/web"
	"jig/workflow"
)

func TestTUILocalBackendSlowObserverDoesNotBlockAdvanceAndResumesEvents(t *testing.T) {
	ctx := context.Background()
	agent := func(_ context.Context, input workflow.AgentInput) (string, error) {
		if input.EmitOutput != nil {
			for i := 0; i < 256; i++ {
				input.EmitOutput(strconv.Itoa(i))
			}
		}
		return "complete response", nil
	}
	service, err := core.OpenWithAgent(ctx, filepath.Join(t.TempDir(), "state.db"), agent)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	definition, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PublishWorkflow(ctx, definition); err != nil {
		t.Fatal(err)
	}
	state, err := service.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stream, cancel := (tui.LocalBackend{Service: service}).Subscribe(ctx, state.ID, 1)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := service.Advance(ctx, state.ID, state.Revision)
		finished <- err
	}()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("Advance failed with a slow TUI observer: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Advance blocked on a slow TUI observer")
	}

	disconnected, durableEvent := false, false
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for !disconnected || !durableEvent {
		select {
		case item, ok := <-stream:
			if !ok {
				t.Fatalf("local stream closed before reconnect evidence: disconnected=%v durable=%v", disconnected, durableEvent)
			}
			if item.Error != nil {
				if !strings.Contains(item.Error.Error(), "output observer disconnected") {
					t.Errorf("observer error = %v", item.Error)
				}
				disconnected = true
			}
			if item.Event != nil && item.Event.Seq > 1 {
				durableEvent = true
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for observer recovery: disconnected=%v durable=%v", disconnected, durableEvent)
		}
	}
	cancel()
}

func TestTUIHTTPAdvanceDisconnectedObserverReceivesEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var calls atomic.Int32
	agent := func(run context.Context, input workflow.AgentInput) (string, error) {
		calls.Add(1)
		input.EmitOutput("draft")
		select {
		case <-run.Done():
			return "", run.Err()
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	service, err := core.OpenWithAgent(ctx, filepath.Join(t.TempDir(), "state.db"), agent)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	raw, err := os.ReadFile("../examples/quickstart.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.PublishWorkflow(ctx, raw); err != nil {
		t.Fatal(err)
	}
	state, err := service.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, _, cursor, err := service.ReadEventBatch(ctx, state.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(web.New(service))
	defer server.Close()
	backend, err := tui.NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	stream, stop := backend.Subscribe(ctx, state.ID, cursor)
	defer stop()
	read := func() tui.StreamItem {
		t.Helper()
		select {
		case item, ok := <-stream:
			if !ok || item.Error != nil {
				t.Fatalf("observer disconnected: %+v", item)
			}
			return item
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return tui.StreamItem{}
		}
	}
	if !read().Ready {
		t.Fatal("observer not ready")
	}
	write, disconnect := context.WithCancel(ctx)
	defer disconnect()
	result := make(chan error, 1)
	go func() {
		_, err := backend.Advance(write, state.ID, state.Revision)
		result <- err
	}()
	first := read().Output
	if first == nil || first.Kind != "output_delta" || first.Text != "draft" || first.OperationID == "" {
		t.Fatalf("draft=%+v", first)
	}
	disconnect()
	if err := <-result; err == nil {
		t.Fatal("write unexpectedly succeeded")
	}
	end := read().Output
	if end == nil || end.Kind != "output_end" || end.OperationID != first.OperationID || end.BaseRevision == nil || *end.BaseRevision != state.Revision {
		t.Fatalf("end=%+v", end)
	}
	current, events, after, err := backend.ReadEventBatch(ctx, state.ID, cursor)
	if err != nil || calls.Load() != 1 || current.Revision != state.Revision || after != cursor || len(events) != 0 {
		t.Fatalf("calls=%d current=%+v events=%+v cursor=%d err=%v", calls.Load(), current, events, after, err)
	}
}
