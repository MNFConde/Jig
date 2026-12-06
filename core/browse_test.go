package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"jig/session"
)

func TestSessionAndEventPagesKeepStableCursorsAndState(t *testing.T) {
	ctx := context.Background()
	service, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	states := make([]session.Session, 3)
	for index := range states {
		workDir := t.TempDir()
		states[index], err = service.Create(ctx, workDir)
		if err != nil {
			t.Fatalf("create session %d: %v", index, err)
		}
	}
	firstPage, err := service.ListSessions(ctx, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(firstPage.Items) != 2 || firstPage.Items[0].ID != states[2].ID || firstPage.Items[1].ID != states[1].ID || firstPage.NextCursor == "" {
		t.Fatalf("first session page = %+v", firstPage)
	}
	if firstPage.Items[0].WorkDir != states[2].WorkDir || firstPage.Items[0].WorkflowVersion != states[2].WorkflowVersion || firstPage.Items[0].UpdatedAt == nil {
		t.Fatalf("session summary omitted persisted metadata: %+v", firstPage.Items[0])
	}

	newer, err := service.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	secondPage, err := service.ListSessions(ctx, 2, firstPage.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(secondPage.Items) != 1 || secondPage.Items[0].ID != states[0].ID || secondPage.NextCursor != "" {
		t.Fatalf("stable second session page = %+v; newer session %s must not shift it", secondPage, newer.ID)
	}
	if _, err := service.ListSessions(ctx, 0, ""); !errors.Is(err, session.ErrInvalid) {
		t.Fatalf("zero session limit error = %v, want invalid request", err)
	}
	if _, err := service.ListSessions(ctx, 2, "bad-cursor"); !errors.Is(err, session.ErrInvalid) {
		t.Fatalf("malformed session cursor error = %v, want invalid request", err)
	}

	pageState, events, cursor, err := service.ReadEventPage(ctx, states[2].ID, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if pageState.Revision != states[2].Revision || len(events) != 1 || events[0].Type != "session_created" || cursor != events[0].Seq {
		t.Fatalf("first event page state=%+v events=%+v cursor=%d", pageState, events, cursor)
	}
	updated, err := service.Append(ctx, states[2].ID, states[2].Revision, "first durable message")
	if err != nil {
		t.Fatal(err)
	}
	pageState, events, cursor, err = service.ReadEventPage(ctx, states[2].ID, cursor, 1)
	if err != nil {
		t.Fatal(err)
	}
	if pageState.Revision != updated.Revision || len(events) != 1 || events[0].Type != "message" || events[0].Seq <= 1 || cursor != events[0].Seq {
		t.Fatalf("message event page state=%+v events=%+v cursor=%d", pageState, events, cursor)
	}
	if _, err := service.Append(ctx, states[2].ID, updated.Revision, "second durable message"); err != nil {
		t.Fatal(err)
	}
	pageState, events, nextCursor, err := service.ReadEventPage(ctx, states[2].ID, cursor, 1)
	if err != nil {
		t.Fatal(err)
	}
	if pageState.Revision != updated.Revision+1 || len(events) != 1 || events[0].Seq <= cursor || nextCursor != events[0].Seq {
		t.Fatalf("second message page state=%+v events=%+v cursor=%d", pageState, events, nextCursor)
	}
	if _, _, _, err := service.ReadEventPage(ctx, states[2].ID, 0, 0); !errors.Is(err, session.ErrInvalid) {
		t.Fatalf("zero event limit error = %v, want invalid request", err)
	}
	if _, _, _, err := service.ReadEventPage(ctx, states[2].ID, -1, 1); !errors.Is(err, session.ErrInvalid) {
		t.Fatalf("negative event cursor error = %v, want invalid request", err)
	}
}

func TestValidateWorkflowReturnsVersionAndRejectsInvalidInput(t *testing.T) {
	input, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	validated, err := ValidateWorkflow(context.Background(), input)
	if err != nil || validated.Version == "" || validated.Status != "validated" {
		t.Fatalf("valid workflow result=%+v err=%v", validated, err)
	}
	if _, err := ValidateWorkflow(context.Background(), []byte(`{"schema_version": 1,`)); !errors.Is(err, session.ErrInvalid) {
		t.Fatalf("invalid workflow error=%v, want invalid input", err)
	}
}

func TestServiceConfirmationFencesInvalidAndDuplicateRecovery(t *testing.T) {
	ctx := context.Background()
	service, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	state, err := service.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := service.store.Claim(ctx, state.ID, state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := attempt.Action(ctx, "command:manual"); err != nil {
		t.Fatal(err)
	}
	pending, err := attempt.Commit(ctx, "pending_confirmation", nil, []session.Event{{Type: "action_pending_confirmation", NodeID: "manual", Step: 1}})
	if err != nil {
		t.Fatal(err)
	}

	invalid := []byte(`{"exit_code":null,"stdout":"unknown","stderr":"","stdout_truncated":false,"stderr_truncated":false}`)
	if _, err := service.Confirm(ctx, pending.ID, pending.Revision, "command:manual", invalid); !errors.Is(err, session.ErrInvalid) {
		t.Fatalf("invalid confirmation error=%v, want invalid request", err)
	}
	unchanged, err := service.Status(ctx, pending.ID)
	if err != nil || unchanged.Revision != pending.Revision || unchanged.Status != "pending_confirmation" {
		t.Fatalf("invalid confirmation changed pending state: %+v err=%v", unchanged, err)
	}

	confirmed, err := service.Confirm(ctx, pending.ID, pending.Revision, "command:manual", []byte(`{"exit_code":0,"stdout":"confirmed","stderr":"","stdout_truncated":false,"stderr_truncated":false}`))
	if err != nil || confirmed.Revision != pending.Revision+1 || confirmed.Status != "ready" {
		t.Fatalf("confirmed state=%+v err=%v", confirmed, err)
	}
	if _, err := service.Confirm(ctx, pending.ID, pending.Revision, "command:manual", []byte(`{"exit_code":0,"stdout":"","stderr":"","stdout_truncated":false,"stderr_truncated":false}`)); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("duplicate confirmation error=%v, want revision conflict", err)
	}
}
