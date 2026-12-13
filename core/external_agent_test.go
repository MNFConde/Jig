package core

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"jig/session"
	"jig/workflow"
)

func TestExternalUnknown(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db := filepath.Join(dir, "probe.db")
	calls := 0
	agent := func(ctx context.Context, in workflow.AgentInput) (string, error) {
		if in.NodeID == "review" {
			calls++
			if err := os.WriteFile(filepath.Join(dir, "effect"), []byte("written"), 0600); err != nil {
				t.Fatal(err)
			}
			return "", io.ErrUnexpectedEOF
		}
		return workflow.FixedAgent(ctx, in)
	}
	s, err := OpenWithExternalAgent(ctx, db, agent)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def := generatedPlanWorkflow(t)
	if _, err = s.PublishWorkflow(ctx, def); err != nil {
		t.Fatal(err)
	}
	st, err := s.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err = s.Append(ctx, st.ID, st.Revision, "probe")
	if err != nil {
		t.Fatal(err)
	}
	base := st.CheckpointID
	st, err = s.Advance(ctx, st.ID, st.Revision)
	if !errors.Is(err, session.ErrPending) || st.Status != "pending_confirmation" || st.CheckpointID != base || calls != 1 {
		t.Fatalf("status=%s calls=%d error=%v", st.Status, calls, err)
	}
	if _, err = s.Advance(ctx, st.ID, st.Revision); !errors.Is(err, session.ErrPending) || calls != 1 {
		t.Fatal("replayed", err)
	}
	failure, err := s.Failure(ctx, st.ID)
	if err != nil || len(failure.Recovery) != 2 {
		t.Fatal("missing recovery", failure, err)
	}
	key := "agent:1:review"
	if _, err = s.Confirm(ctx, st.ID, st.Revision, key, []byte("{}")); !errors.Is(err, session.ErrInvalid) {
		t.Fatal(err)
	}
	st, err = s.Confirm(ctx, st.ID, st.Revision, key, []byte(`"verified"`))
	if err != nil {
		t.Fatal(err)
	}
	st, err = s.Advance(ctx, st.ID, st.Revision)
	if err != nil || calls != 1 || st.Status != "completed" {
		t.Fatalf("confirmation: %s %d %v", st.Status, calls, err)
	}
}

func TestExternalRewindAndRetry(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	calls := 0
	var s *Service
	var first session.Session
	agent := func(ctx context.Context, in workflow.AgentInput) (string, error) {
		if in.Kind == workflow.KindSplit {
			return `{"steps":[{"id":"a","title":"One"},{"id":"b","title":"Two"}]}`, nil
		}
		if in.Step == 2 {
			calls++
			if calls == 1 {
				if _, err := s.Advance(ctx, first.ID, first.Revision); !errors.Is(err, session.ErrConflict) {
					return "", errors.New("competing advance accepted")
				}
				return "discarded future", nil
			}
			for _, msg := range in.Messages {
				if msg == "discarded future" {
					return "", errors.New("future leaked")
				}
			}
			return "new result", nil
		}
		return workflow.FixedAgent(ctx, in)
	}
	var err error
	s, err = OpenWithExternalAgent(ctx, filepath.Join(dir, "probe.db"), agent)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.PublishWorkflow(ctx, generatedPlanWorkflow(t)); err != nil {
		t.Fatal(err)
	}
	st, err := s.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	first, err = s.Advance(ctx, st.ID, st.Revision)
	if err != nil {
		t.Fatal(err)
	}
	done, err := s.Advance(ctx, st.ID, first.Revision)
	if err != nil {
		t.Fatal(err)
	}
	back, err := s.Rewind(ctx, st.ID, done.Revision, first.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := s.Advance(ctx, st.ID, back.Revision)
	if !errors.Is(err, session.ErrPending) || calls != 1 || pending.CheckpointID != back.CheckpointID {
		t.Fatalf("future reused or replayed: %s calls=%d err=%v", pending.Status, calls, err)
	}
	if _, err = s.Rewind(ctx, st.ID, pending.Revision, first.CheckpointID); !errors.Is(err, session.ErrPending) {
		t.Fatal("rewind escaped pending", err)
	}
	key := "agent:2:review"
	retry, err := s.Retry(ctx, st.ID, pending.Revision, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Retry(ctx, st.ID, pending.Revision, key); !errors.Is(err, session.ErrConflict) {
		t.Fatal("duplicate retry", err)
	}
	done, err = s.Advance(ctx, st.ID, retry.Revision)
	if err != nil || calls != 2 || done.Status != "completed" {
		t.Fatal(done.Status, calls, err)
	}
}
