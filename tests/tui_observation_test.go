package tests

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"jig/core"
	"jig/tui"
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
