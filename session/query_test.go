package session

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestReadEventBatchUsesExclusiveCursorAndKeepsEmptyCursor(t *testing.T) {
	ctx := context.Background()
	store, state := testStore(t)
	state, err := store.Append(ctx, state.ID, state.Revision, "first")
	if err != nil {
		t.Fatal(err)
	}
	state, err = store.Append(ctx, state.ID, state.Revision, "second")
	if err != nil {
		t.Fatal(err)
	}

	got, events, cursor, err := store.ReadEventBatch(ctx, state.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != state.Revision || got.CheckpointID != state.CheckpointID || len(events) != 2 || cursor != 3 {
		t.Fatalf("batch state=%+v events=%+v cursor=%d", got, events, cursor)
	}
	for i, want := range []string{"first", "second"} {
		event := events[i]
		var data struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(event.Data, &data); err != nil {
			t.Fatal(err)
		}
		if event.Seq != int64(i+2) || event.Type != "message" || event.SessionID != state.ID || event.WorkflowVersion != state.WorkflowVersion || data.Text != want {
			t.Fatalf("event[%d] = %+v data=%+v", i, event, data)
		}
	}

	_, empty, cursor, err := store.ReadEventBatch(ctx, state.ID, 3)
	if err != nil || len(empty) != 0 || cursor != 3 {
		t.Fatalf("empty batch at end = events %v cursor %d err %v", empty, cursor, err)
	}
	_, empty, cursor, err = store.ReadEventBatch(ctx, state.ID, 99)
	if err != nil || len(empty) != 0 || cursor != 99 {
		t.Fatalf("empty batch beyond end = events %v cursor %d err %v", empty, cursor, err)
	}
	if _, _, _, err := store.ReadEventBatch(ctx, state.ID, -1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("negative batch cursor = %v, want ErrInvalid", err)
	}
	if _, _, _, err := store.ReadEventBatch(ctx, "missing", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("batch for missing session = %v, want ErrNotFound", err)
	}
}

func TestFailureQueryReportsPendingActionAndRetryableFailure(t *testing.T) {
	ctx := context.Background()
	t.Run("pending action", func(t *testing.T) {
		store, state := testStore(t)
		advance, err := store.Claim(ctx, state.ID, state.Revision)
		if err != nil {
			t.Fatal(err)
		}
		if _, launch, err := advance.Action(ctx, "command:build"); err != nil || !launch {
			t.Fatalf("record action intent: launch=%v err=%v", launch, err)
		}
		pending, err := advance.Commit(ctx, "pending_confirmation", nil, []Event{{Type: "action_pending_confirmation", NodeID: "build", Step: 1}})
		if err != nil {
			t.Fatal(err)
		}
		failure, err := store.Failure(ctx, pending.ID)
		if err != nil {
			t.Fatal(err)
		}
		if failure.Status != "pending_confirmation" || failure.Revision != pending.Revision || len(failure.Events) != 1 || failure.Events[0].Type != "action_pending_confirmation" || failure.Events[0].NodeID != "build" {
			t.Fatalf("pending failure details = %+v", failure)
		}
		if len(failure.Actions) != 1 || failure.Actions[0].Key != "command:build" || failure.Actions[0].HasResult || len(failure.Recovery) != 2 || failure.Recovery[0] != "confirm" || failure.Recovery[1] != "retry" {
			t.Fatalf("pending recovery details = %+v", failure)
		}
	})

	t.Run("retryable model failure", func(t *testing.T) {
		store, state := testStore(t)
		advance, err := store.Claim(ctx, state.ID, state.Revision)
		if err != nil {
			t.Fatal(err)
		}
		failed, err := advance.Commit(ctx, "failed", nil, []Event{{
			Type:   "failure_diagnostic",
			NodeID: "planner",
			Step:   2,
			Data:   json.RawMessage(`{"code":"model_timeout","message":"request timed out"}`),
		}})
		if err != nil {
			t.Fatal(err)
		}
		failure, err := store.Failure(ctx, failed.ID)
		if err != nil {
			t.Fatal(err)
		}
		if failure.Status != "failed" || len(failure.Events) != 1 || failure.Events[0].NodeID != "planner" || len(failure.Recovery) != 1 || failure.Recovery[0] != "retry" {
			t.Fatalf("retryable failure details = %+v", failure)
		}
		recovered, err := store.Retry(ctx, failed.ID, failed.Revision, "")
		if err != nil {
			t.Fatal(err)
		}
		if recovered.Status != "ready" || recovered.Revision != failed.Revision+1 {
			t.Fatalf("retried failure = %+v", recovered)
		}
		failure, err = store.Failure(ctx, recovered.ID)
		if err != nil {
			t.Fatal(err)
		}
		if failure.Status != "ready" || len(failure.Events) != 0 || len(failure.Recovery) != 0 {
			t.Fatalf("failure query after recovery = %+v", failure)
		}
	})

	t.Run("terminal command failure", func(t *testing.T) {
		store, state := testStore(t)
		advance, err := store.Claim(ctx, state.ID, state.Revision)
		if err != nil {
			t.Fatal(err)
		}
		failed, err := advance.Commit(ctx, "failed", nil, []Event{{
			Type:   "failure_diagnostic",
			NodeID: "command",
			Data:   json.RawMessage(`{"code":"command_failed","message":"exit code 1"}`),
		}})
		if err != nil {
			t.Fatal(err)
		}
		failure, err := store.Failure(ctx, failed.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(failure.Events) != 1 || len(failure.Recovery) != 0 {
			t.Fatalf("terminal command failure exposed retry: %+v", failure)
		}
	})
}
