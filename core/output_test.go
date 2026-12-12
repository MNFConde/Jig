package core

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func TestOutputEndsAfterCommitFailureOrClarification(t *testing.T) {
	for _, mode := range []string{"commit-failure", "clarification"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			db := filepath.Join(t.TempDir(), "state.db")
			agent := func(ctx context.Context, input workflow.AgentInput) (string, error) {
				if input.NodeID == "plan" {
					input.EmitOutput("transient-only")
					if mode == "clarification" {
						return `{"jig_clarification":"which?"}`, nil
					}
				}
				return workflow.FixedAgent(ctx, input)
			}
			svc, err := OpenWithAgent(ctx, db, agent)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			raw, err := os.ReadFile("../examples/quickstart.json")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = svc.PublishWorkflow(ctx, raw); err != nil {
				t.Fatal(err)
			}
			state, err := svc.Create(ctx, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			_, _, cursor, err := svc.ReadEventBatch(ctx, state.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "commit-failure" {
				conn, err := sql.Open("sqlite", db)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				if _, err = conn.ExecContext(ctx, `CREATE TRIGGER reject_commit BEFORE INSERT ON events BEGIN SELECT RAISE(ABORT,'reject test commit'); END`); err != nil {
					t.Fatal(err)
				}
			}
			frames, stop := svc.SubscribeOutput(ctx, state.ID)
			defer stop()
			_, advanceErr := svc.Advance(ctx, state.ID, state.Revision)
			next := func() OutputFrame {
				t.Helper()
				select {
				case frame := <-frames:
					return frame
				case <-time.After(3 * time.Second):
					t.Fatal("output not delivered")
					return OutputFrame{}
				}
			}
			first, end := next(), next()
			if first.Kind != "output_delta" || first.Text != "transient-only" || first.OperationID == "" || end.Kind != "output_end" || end.OperationID != first.OperationID || end.BaseRevision == nil || *end.BaseRevision != state.Revision || first.BaseRevision == nil || *first.BaseRevision != state.Revision {
				t.Fatalf("first=%+v end=%+v", first, end)
			}
			stop()
			if err = svc.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(ctx, db)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			current, events, after, err := reopened.ReadEventBatch(ctx, state.ID, cursor)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "commit-failure" {
				if advanceErr == nil || !strings.Contains(advanceErr.Error(), "reject test commit") || len(events) != 0 || after != cursor || current.Revision != state.Revision {
					t.Fatalf("commit err=%v events=%+v cursor=%d state=%+v", advanceErr, events, after, current)
				}
			} else if advanceErr != nil || len(events) != 1 || events[0].Type != "clarification_requested" || strings.Contains(string(events[0].Data), "transient-only") || after != cursor+1 || current.Clarification == nil {
				t.Fatalf("clarification err=%v events=%+v cursor=%d state=%+v", advanceErr, events, after, current)
			}
		})
	}
}
