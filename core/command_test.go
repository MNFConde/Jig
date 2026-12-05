package core

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"jig/session"
	"jig/workflow"
)

func TestCommandUnknownCleanupRequiresConfirmation(t *testing.T) {
	ctx := t.Context()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Publish(ctx, "v1", []byte("snapshot")); err != nil {
		t.Fatal(err)
	}
	state, err := store.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := store.Claim(ctx, state.ID, state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = attempt.Close() })
	_, err = runActionWithExecutor(ctx, attempt, workflow.Node{ID: "command"}, 1, func(context.Context, string, workflow.Node) (workflow.CommandResult, error) {
		return workflow.CommandResult{ExitCode: -1, Error: "cleanup failed"}, errors.New("cleanup failed")
	})
	if !errors.Is(err, session.ErrPending) {
		t.Fatalf("unconfirmed cleanup: got %v, want pending confirmation", err)
	}
	if _, _, err := attempt.Action(ctx, "1:command"); !errors.Is(err, session.ErrPending) {
		t.Fatalf("action result was saved or replayed: %v", err)
	}
}
