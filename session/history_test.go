package session

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestRewindPreservesEventsAndDoesNotReplayLaterMessages(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Publish(ctx, "v1", []byte(`{"schema_version":1}`)); err != nil {
		t.Fatal(err)
	}
	state, err := store.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	initialCheckpoint := state.CheckpointID
	state, err = store.Append(ctx, state.ID, state.Revision, "first")
	if err != nil {
		t.Fatal(err)
	}
	state, err = store.Append(ctx, state.ID, state.Revision, "second")
	if err != nil {
		t.Fatal(err)
	}
	advance, err := store.Claim(ctx, state.ID, state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	paused, err := advance.Commit(ctx, "paused", []byte("graph-one"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO checkpoint_plans(session_id,checkpoint_id,workflow_version,steps,plan_response,plan_context) VALUES(?,?,?,?,?,?)`, state.ID, paused.CheckpointID, state.WorkflowVersion, []byte(`[{"id":"original","title":"Original"}]`), "original response", "original context"); err != nil {
		t.Fatal(err)
	}
	later, err := store.Append(ctx, paused.ID, paused.Revision, "after checkpoint")
	if err != nil {
		t.Fatal(err)
	}
	items, err := store.Checkpoints(ctx, later.ID)
	if err != nil || len(items) != 2 {
		t.Fatalf("checkpoints=%+v err=%v", items, err)
	}
	rewound, err := store.Rewind(ctx, later.ID, later.Revision, paused.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	var planCount int
	if err := store.db.QueryRowContext(ctx, `SELECT count(*) FROM checkpoint_plans WHERE session_id=? AND checkpoint_id=?`, later.ID, paused.CheckpointID).Scan(&planCount); err != nil {
		t.Fatal(err)
	}
	if planCount != 1 {
		t.Fatalf("rewind did not retain selected checkpoint plan: %d", planCount)
	}
	if rewound.Revision != later.Revision+1 || rewound.WorkflowVersion != paused.WorkflowVersion {
		t.Fatalf("rewind=%+v", rewound)
	}
	fork, err := store.Fork(ctx, rewound.ID, rewound.Revision, paused.CheckpointID, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if fork.WorkflowVersion != paused.WorkflowVersion || fork.ID == rewound.ID {
		t.Fatalf("fork=%+v", fork)
	}
	claim, err := store.Claim(ctx, fork.ID, fork.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(claim.Messages) != 2 || claim.Messages[0] != "first" || claim.Messages[1] != "second" {
		t.Fatalf("fork context=%q", claim.Messages)
	}
	if claim.PlanResponse != "original response" || len(claim.Plan) != 1 || claim.Plan[0].ID != "original" {
		t.Fatalf("fork plan=%+v response=%q", claim.Plan, claim.PlanResponse)
	}
	_ = claim.Close()
	events, err := store.Events(ctx, later.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	foundLater, foundRewind := false, false
	for _, event := range events {
		foundLater = foundLater || event.Type == "message" && string(event.Data) == `{"text":"after checkpoint"}`
		foundRewind = foundRewind || event.Type == "session_rewound"
	}
	if !foundLater || !foundRewind {
		t.Fatalf("rewind removed history: %+v", events)
	}
	emptyFork, err := store.Fork(ctx, rewound.ID, rewound.Revision, initialCheckpoint, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	claim, err = store.Claim(ctx, emptyFork.ID, emptyFork.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(claim.Plan) != 0 || claim.PlanResponse != "" {
		t.Fatalf("empty checkpoint inherited another plan: %+v %q", claim.Plan, claim.PlanResponse)
	}
	_ = claim.Close()
	claim, err = store.Claim(ctx, rewound.ID, rewound.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(claim.Messages) != 2 || claim.Messages[0] != "first" || claim.Messages[1] != "second" {
		t.Fatalf("rewind replayed later message: %q", claim.Messages)
	}
	if claim.PlanResponse != "original response" || len(claim.Plan) != 1 || claim.Plan[0].ID != "original" {
		t.Fatalf("rewind plan=%+v response=%q", claim.Plan, claim.PlanResponse)
	}
	_ = claim.Close()
}

func TestRewindRejectsUnknownAction(t *testing.T) {
	ctx := context.Background()
	store, state := testStore(t)
	if _, err := store.db.ExecContext(ctx, `INSERT INTO action_journal(session_id,initial_checkpoint_id,action_key,result,has_result) VALUES(?,?,?,NULL,0)`, state.ID, state.CheckpointID, "unknown"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Rewind(ctx, state.ID, state.Revision, state.CheckpointID); !errors.Is(err, ErrPending) {
		t.Fatalf("rewind unknown action=%v", err)
	}
}

func TestRewindCarriesKnownActionResultToNewCheckpoint(t *testing.T) {
	ctx := context.Background()
	store, state := testStore(t)
	initialCheckpoint := state.CheckpointID
	advance, err := store.Claim(ctx, state.ID, state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	stored, launch, err := advance.Action(ctx, "1:command")
	if err != nil || !launch || stored != nil {
		t.Fatalf("initial action launch=%v result=%q err=%v", launch, stored, err)
	}
	if err := advance.SaveAction(ctx, "1:command", []byte(`{"exit_code":0}`)); err != nil {
		t.Fatal(err)
	}
	paused, err := advance.Commit(ctx, "paused", []byte("graph"), nil)
	if err != nil {
		t.Fatal(err)
	}
	rewound, err := store.Rewind(ctx, paused.ID, paused.Revision, initialCheckpoint)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := store.Claim(ctx, rewound.ID, rewound.Revision)
	if err != nil {
		t.Fatal(err)
	}
	got, launch, err := retry.Action(ctx, "1:command")
	if err != nil || launch || string(got) != `{"exit_code":0}` {
		t.Fatalf("rewound action launch=%v result=%q err=%v", launch, got, err)
	}
	_ = retry.Close()
}

func TestLegacyCheckpointReconstructsExactRepeatedMessageSources(t *testing.T) {
	ctx := context.Background()
	store, state := testStore(t)
	state, err := store.Append(ctx, state.ID, state.Revision, "repeat")
	if err != nil {
		t.Fatal(err)
	}
	state, err = store.Append(ctx, state.ID, state.Revision, "repeat")
	if err != nil {
		t.Fatal(err)
	}
	advance, err := store.Claim(ctx, state.ID, state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	paused, err := advance.Commit(ctx, "paused", []byte("legacy-graph"), nil)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.Claim(ctx, paused.ID, paused.Revision)
	if err != nil {
		t.Fatal(err)
	}
	defer claim.Close()
	events, err := store.Events(ctx, state.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var expected []int64
	for _, event := range events {
		if event.Type == "message" {
			expected = append(expected, event.Seq)
		}
	}
	if len(claim.Messages) != 2 || claim.Messages[0] != "repeat" || claim.Messages[1] != "repeat" || len(claim.MessageSources) != 2 || claim.MessageSources[0] != expected[0] || claim.MessageSources[1] != expected[1] {
		t.Fatalf("legacy messages=%q sources=%v expected=%v", claim.Messages, claim.MessageSources, expected)
	}
}

func TestForkRejectsUnknownActionOutsideSelectedCheckpoint(t *testing.T) {
	ctx := context.Background()
	store, state := testStore(t)
	advance, err := store.Claim(ctx, state.ID, state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	progressed, err := advance.Commit(ctx, "paused", []byte("graph"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO action_journal(session_id,initial_checkpoint_id,action_key,result,has_result) VALUES(?,?,?,NULL,0)`, state.ID, progressed.CheckpointID, "unknown-later"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Fork(ctx, state.ID, progressed.Revision, state.CheckpointID, t.TempDir()); !errors.Is(err, ErrPending) {
		t.Fatalf("fork bypassed unknown later action: %v", err)
	}
}

func TestSchemaV3MigratesCheckpointHistory(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Publish(ctx, "v1", []byte(`{"schema_version":1}`)); err != nil {
		t.Fatal(err)
	}
	legacy, err := store.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO session_plans(session_id,workflow_version,steps,plan_response,plan_context) VALUES(?,?,?,?,?)`, legacy.ID, legacy.WorkflowVersion, []byte(`[{"id":"old","title":"Old"}]`), "legacy response", "legacy context"); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"status", "messages", "event_seq"} {
		if _, err := store.db.ExecContext(ctx, "ALTER TABLE checkpoints DROP COLUMN "+column); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.ExecContext(ctx, `PRAGMA user_version=3`); err != nil {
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
	var version int
	if err := store.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 6 {
		t.Fatalf("schema version=%d", version)
	}
	var columns int
	if err := store.db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('checkpoints') WHERE name IN ('event_seq','messages','status')`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if columns != 3 {
		t.Fatalf("history columns=%d", columns)
	}
	var response string
	if err := store.db.QueryRowContext(ctx, `SELECT plan_response FROM checkpoint_plans WHERE session_id=? AND checkpoint_id=?`, legacy.ID, legacy.CheckpointID).Scan(&response); err != nil || response != "legacy response" {
		t.Fatalf("migrated plan=%q err=%v", response, err)
	}
}
