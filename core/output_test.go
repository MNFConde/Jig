package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jig/workflow"
)

func TestOutputSubscriptionPreservesOrderAndCanCancel(t *testing.T) {
	hub := newOutputHub()
	frames, cancel := hub.subscribe(context.Background(), "session-a")
	defer cancel()
	for i := 0; i < 20; i++ {
		hub.publish("session-a", OutputFrame{Kind: "output_delta", Text: fmt.Sprint(i)})
	}
	for i := 0; i < 20; i++ {
		select {
		case frame := <-frames:
			if frame.Text != fmt.Sprint(i) {
				t.Fatalf("frame %d text=%q", i, frame.Text)
			}
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for frame %d", i)
		}
	}
	cancel()
	select {
	case _, ok := <-frames:
		if ok {
			t.Fatal("subscription remained open after cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("subscription did not close")
	}
	if got := len(hub.subscribers["session-a"]); got != 0 {
		t.Fatalf("active subscribers after cancel=%d", got)
	}
}

func TestSlowOutputSubscriberIsDisconnectedWithoutBlockingPublisher(t *testing.T) {
	hub := newOutputHub()
	frames, _ := hub.subscribe(context.Background(), "session-a")
	started := time.Now()
	for i := 0; i < outputQueueCapacity*4; i++ {
		hub.publish("session-a", OutputFrame{Text: fmt.Sprint(i)})
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("publish blocked for %s", elapsed)
	}
	count := 0
	deadline := time.After(time.Second)
	for {
		select {
		case _, ok := <-frames:
			if !ok {
				if count > 1 {
					t.Fatalf("subscriber delivered %d queued frames after overflow", count)
				}
				goto closed
			}
			count++
		case <-deadline:
			t.Fatal("slow subscriber channel did not close")
		}
	}

closed:
	if got := len(hub.subscribers["session-a"]); got != 0 {
		t.Fatalf("active subscribers after overflow=%d", got)
	}
}

func TestAdvanceEmitsObservedOutputBeforeCommit(t *testing.T) {
	ctx := context.Background()
	entered := make(chan struct{})
	release := make(chan struct{})
	agent := func(_ context.Context, input workflow.AgentInput) (string, error) {
		if input.EmitOutput != nil {
			input.EmitOutput("live text")
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return "complete response", nil
	}
	svc, err := OpenWithAgent(ctx, filepath.Join(t.TempDir(), "state.db"), agent)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	definition, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishWorkflow(ctx, definition); err != nil {
		t.Fatal(err)
	}
	state, err := svc.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state, err = svc.Append(ctx, state.ID, state.Revision, "run")
	if err != nil {
		t.Fatal(err)
	}
	frames, stop := svc.SubscribeOutput(ctx, state.ID)
	defer stop()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, _ = svc.Advance(ctx, state.ID, state.Revision)
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("agent did not start")
	}
	select {
	case frame := <-frames:
		if frame.Kind != "output_delta" || frame.OperationID == "" || frame.NodeID == "" || frame.Text != "live text" {
			t.Fatalf("unexpected output frame: %+v", frame)
		}
	case <-time.After(time.Second):
		t.Fatal("no live output before Advance completed")
	}
	select {
	case <-finished:
		t.Fatal("Advance completed before output was released")
	default:
	}
	close(release)
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("Advance did not finish after release")
	}
}

func TestSlowObserverDisconnectDoesNotInterruptAdvance(t *testing.T) {
	ctx := context.Background()
	agent := func(_ context.Context, input workflow.AgentInput) (string, error) {
		if input.EmitOutput != nil && input.NodeID == "plan" {
			for i := 0; i < outputQueueCapacity*2; i++ {
				input.EmitOutput(fmt.Sprint(i))
			}
		}
		return "complete response", nil
	}
	svc, err := OpenWithAgent(ctx, filepath.Join(t.TempDir(), "state.db"), agent)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	definition, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishWorkflow(ctx, definition); err != nil {
		t.Fatal(err)
	}
	state, err := svc.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	frames, _ := svc.SubscribeOutput(ctx, state.ID)
	finished := make(chan error, 1)
	go func() {
		_, err := svc.Advance(ctx, state.ID, state.Revision)
		finished <- err
	}()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("slow observer affected Advance: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Advance blocked on a slow observer")
	}
	count := 0
	deadline := time.After(time.Second)
	for {
		select {
		case _, ok := <-frames:
			if !ok {
				if count > 1 {
					t.Fatalf("overflowed observer received %d frames after disconnect", count)
				}
				return
			}
			count++
		case <-deadline:
			t.Fatal("overflowed observer channel did not close")
		}
	}
}
