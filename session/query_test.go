package session

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestListSessionsPaginatesInCreationOrderAndUpdatesTimestamp(t *testing.T) {
	ctx := context.Background()
	store, first := testStore(t)
	created := []Session{first}
	for range 4 {
		item, err := store.Create(ctx, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		created = append(created, item)
	}
	firstPage, err := store.ListSessions(ctx, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(firstPage.Items) != 2 || firstPage.NextCursor == "" || firstPage.Items[0].ID != created[4].ID || firstPage.Items[1].ID != created[3].ID {
		t.Fatalf("first page = %+v", firstPage)
	}
	inserted, err := store.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	secondPage, err := store.ListSessions(ctx, 2, firstPage.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(secondPage.Items) != 2 || secondPage.NextCursor == "" || secondPage.Items[0].ID != created[2].ID || secondPage.Items[1].ID != created[1].ID || secondPage.Items[0].ID == inserted.ID || secondPage.Items[1].ID == inserted.ID {
		t.Fatalf("second page = %+v", secondPage)
	}
	lastPage, err := store.ListSessions(ctx, 2, secondPage.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(lastPage.Items) != 1 || lastPage.NextCursor != "" || lastPage.Items[0].ID != created[0].ID {
		t.Fatalf("last page = %+v", lastPage)
	}
	if lastPage.Items[0].UpdatedAt == nil || lastPage.Items[0].Status != "ready" || lastPage.Items[0].Revision != 0 || lastPage.Items[0].WorkflowVersion != first.WorkflowVersion || lastPage.Items[0].WorkDir != first.WorkDir {
		t.Fatalf("summary omitted session metadata: %+v", lastPage.Items[0])
	}
	before := *lastPage.Items[0].UpdatedAt
	if _, err := store.Append(ctx, first.ID, first.Revision, "update time"); err != nil {
		t.Fatal(err)
	}
	updated, err := store.ListSessions(ctx, 20, "")
	if err != nil {
		t.Fatal(err)
	}
	var updatedFirst SessionSummary
	for _, item := range updated.Items {
		if item.ID == first.ID {
			updatedFirst = item
		}
	}
	if updatedFirst.UpdatedAt == nil || !updatedFirst.UpdatedAt.After(before) {
		t.Fatalf("update timestamp did not advance: before=%s summary=%+v page=%+v", before, updatedFirst, updated)
	}

	if _, err := store.ListSessions(ctx, 0, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero page limit = %v, want ErrInvalid", err)
	}
	if _, err := store.ListSessions(ctx, 1, "not-a-cursor"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad cursor = %v, want ErrInvalid", err)
	}
}

func TestLegacySessionSummaryTimestampRemainsUnknown(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Publish(ctx, "workflow-v1", []byte(`{"schema_version":1}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(ctx, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `ALTER TABLE sessions DROP COLUMN updated_at; PRAGMA user_version=6`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	page, err := store.ListSessions(ctx, 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].UpdatedAt != nil {
		t.Fatalf("legacy summary timestamp = %+v, want unknown", page.Items)
	}
}

func TestReadEventPagePaginatesDurableEventsWithoutChangingUnboundedBatch(t *testing.T) {
	ctx := context.Background()
	store, state := testStore(t)
	for _, text := range []string{"one", "two", "three"} {
		var err error
		state, err = store.Append(ctx, state.ID, state.Revision, text)
		if err != nil {
			t.Fatal(err)
		}
	}
	got, first, cursor, err := store.ReadEventPage(ctx, state.ID, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != state.Revision || len(first) != 2 || first[0].Seq != 1 || first[1].Seq != 2 || cursor != 2 {
		t.Fatalf("first event page state=%+v events=%+v cursor=%d", got, first, cursor)
	}
	_, second, cursor, err := store.ReadEventPage(ctx, state.ID, cursor, 2)
	if err != nil || len(second) != 2 || second[0].Seq != 3 || second[1].Seq != 4 || cursor != 4 {
		t.Fatalf("second event page=%+v cursor=%d err=%v", second, cursor, err)
	}
	_, all, cursor, err := store.ReadEventBatch(ctx, state.ID, 0)
	if err != nil || len(all) != 4 || cursor != 4 {
		t.Fatalf("unbounded event batch len=%d cursor=%d err=%v", len(all), cursor, err)
	}
	if _, _, _, err := store.ReadEventPage(ctx, state.ID, 0, 1001); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized event page = %v, want ErrInvalid", err)
	}
	if _, _, _, err := store.ReadEventPage(ctx, state.ID, 0, -1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("negative event page = %v, want ErrInvalid", err)
	}
}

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

func TestLegacyModelDiagnosticsAreProjectedSafely(t *testing.T) {
	ctx := t.Context()
	store, state := testStore(t)
	advance, err := store.Claim(ctx, state.ID, state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	failed, err := advance.Commit(ctx, "failed", nil, []Event{{Type: "failure_diagnostic", NodeID: "review", Data: json.RawMessage(`{"code":"specialist_failed","message":"Bearer secret-response","extra":"secret-header"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	status, err := store.Status(ctx, failed.ID)
	if err != nil {
		t.Fatal(err)
	}
	failure, err := store.Failure(ctx, failed.ID)
	if err != nil {
		t.Fatal(err)
	}
	events, err := store.Events(ctx, failed.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal([]any{status, failure, events})
	if strings.Contains(string(encoded), "secret-") || !strings.Contains(string(encoded), "cause unknown") || len(failure.Recovery) != 1 || failure.Recovery[0] != "retry" {
		t.Fatalf("unsafe projection or lost recovery: %s", encoded)
	}
}
