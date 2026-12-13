package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"jig/core"
	"jig/session"
)

// checkPending reopens the same database in a fresh process, with no
// confirmation or retry authorization.
func checkPending(ctx context.Context, dir, db string) error {
	b, err := os.ReadFile(filepath.Join(dir, sessionFile))
	if err != nil {
		return err
	}
	id := strings.TrimSpace(string(b))
	s, err := core.OpenWithExternalAgent(ctx, db, crushAgent(id))
	if err != nil {
		return err
	}
	defer s.Close()
	st, err := s.Status(ctx, id)
	if err != nil {
		return err
	}
	base := st.CheckpointID
	for i := 0; i < 2; i++ {
		st, err = s.Advance(ctx, id, st.Revision)
		if !errors.Is(err, session.ErrPending) || st.Status != "pending_confirmation" || st.CheckpointID != base {
			return fmt.Errorf("unexpected recovery: status=%s error=%v", st.Status, err)
		}
	}
	failure, err := s.Failure(ctx, id)
	if err != nil {
		return err
	}
	for _, a := range failure.Actions {
		if a.Key == "agent:1:implement" && !a.HasResult {
			fmt.Println("pending implement; automatic resubmission blocked")
			return nil
		}
	}
	return fmt.Errorf("missing unresolved implementation intent")
}
