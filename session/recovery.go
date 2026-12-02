package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"jig/workflow"
)

// Confirm records a caller-supplied result for an unresolved action. It does
// not advance the workflow; the next resume consumes the stored result.
func (s *Store) Confirm(ctx context.Context, id string, revision int64, key string, result []byte) (Session, error) {
	if !json.Valid(result) || !validCommandResult(result) {
		return Session{}, invalid("result must be a valid CommandResult JSON object")
	}
	return s.recoverAction(ctx, id, revision, key, result, false)
}

// Retry explicitly authorizes one launch of an unresolved action on the next
// resume. Known results cannot be replaced or re-executed.
func (s *Store) Retry(ctx context.Context, id string, revision int64, key string) (Session, error) {
	return s.recoverAction(ctx, id, revision, key, nil, true)
}

func (s *Store) recoverAction(ctx context.Context, id string, revision int64, key string, result []byte, retry bool) (Session, error) {
	if err := checkContext(ctx); err != nil {
		return Session{}, err
	}
	if s == nil || s.db == nil || !validID(id) || revision < 0 || (!retry && strings.TrimSpace(key) == "") {
		return Session{}, invalid("store, session, and nonnegative revision are required; confirmation also needs an action key")
	}
	lock, err := s.lockSessionID(id)
	if err != nil {
		return Session{}, err
	}
	defer lock.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, databaseError("begin action recovery", err)
	}
	defer tx.Rollback()
	state, err := readSessionTx(ctx, tx, id)
	if err != nil {
		return Session{}, err
	}
	if state.Revision != revision {
		return Session{}, ErrConflict
	}
	if state.Status != "pending_confirmation" && state.Status != "failed" {
		return Session{}, invalid("session has no recoverable failure")
	}
	if strings.TrimSpace(key) != "" {
		var has, authorized int
		err = tx.QueryRowContext(ctx, `SELECT has_result, retry_authorized FROM action_journal WHERE session_id=? AND initial_checkpoint_id=? AND action_key=?`, id, state.CheckpointID, key).Scan(&has, &authorized)
		if errors.Is(err, sql.ErrNoRows) {
			return Session{}, fmt.Errorf("action %q: %w", key, ErrNotFound)
		}
		if err != nil {
			return Session{}, databaseError("read action for recovery", err)
		}
		if has != 0 || authorized != 0 {
			return Session{}, ErrConflict
		}
		if retry {
			if _, err := tx.ExecContext(ctx, `UPDATE action_journal SET retry_authorized=1 WHERE session_id=? AND initial_checkpoint_id=? AND action_key=? AND has_result=0 AND retry_authorized=0`, id, state.CheckpointID, key); err != nil {
				return Session{}, databaseError("authorize action retry", err)
			}
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE action_journal SET result=?, has_result=1 WHERE session_id=? AND initial_checkpoint_id=? AND action_key=? AND has_result=0 AND retry_authorized=0`, result, id, state.CheckpointID, key); err != nil {
				return Session{}, databaseError("confirm action result", err)
			}
		}
	} else if !retry {
		return Session{}, invalid("action key is required for confirmation")
	}
	var graph []byte
	if err := tx.QueryRowContext(ctx, `SELECT graph FROM checkpoints WHERE session_id=? AND checkpoint_id=?`, id, state.CheckpointID).Scan(&graph); err != nil {
		return Session{}, databaseError("read recovery checkpoint", err)
	}
	recoveryStatus := "paused"
	if graph == nil {
		recoveryStatus = "ready"
	}
	if retry && strings.TrimSpace(key) == "" {
		var diagnostic []byte
		err := tx.QueryRowContext(ctx, `SELECT data FROM events WHERE session_id=? AND seq>(SELECT COALESCE(MAX(seq),0) FROM events WHERE session_id=? AND event_type='failure_recovery_requested') AND event_type IN ('failure_diagnostic','invalid_plan') ORDER BY seq DESC LIMIT 1`, id, id).Scan(&diagnostic)
		if errors.Is(err, sql.ErrNoRows) {
			return Session{}, invalid("failure does not support a no-action retry")
		}
		if err != nil {
			return Session{}, databaseError("read failure recovery type", err)
		}
		var detail struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(diagnostic, &detail)
		if detail.Code == "command_failed" {
			return Session{}, invalid("known command failure is terminal and its result cannot be retried")
		}
		if !retryableFailure(detail.Code) {
			return Session{}, invalid("failure does not support a no-action retry")
		}
		var unresolved int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM action_journal WHERE session_id=? AND initial_checkpoint_id=? AND has_result=0`, id, state.CheckpointID).Scan(&unresolved); err != nil {
			return Session{}, databaseError("check unresolved actions", err)
		}
		if unresolved > 0 {
			return Session{}, ErrPending
		}
	}
	updated, err := updateRevisionTx(ctx, tx, id, revision, `status IN ('pending_confirmation', 'failed')`)
	if err != nil {
		return Session{}, err
	}
	updated.Status = recoveryStatus
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET status=?, owner_token='' WHERE session_id=? AND revision=?`, recoveryStatus, id, revision+1); err != nil {
		return Session{}, databaseError("set recovered session state", err)
	}
	eventData, _ := json.Marshal(struct {
		Action string `json:"action"`
		Kind   string `json:"kind"`
	}{key, map[bool]string{true: "retry", false: "confirm"}[retry]})
	if err := appendEventsTx(ctx, tx, updated, []Event{{Type: "failure_recovery_requested", Data: eventData}}); err != nil {
		return Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return Session{}, databaseError("commit action recovery", err)
	}
	return updated, nil
}

func retryableFailure(code string) bool {
	switch code {
	case "model_timeout", "specialist_failed", "invalid_plan", "model_request_failed", "tool_failed":
		return true
	default:
		return false
	}
}

func validCommandResult(raw []byte) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	for _, name := range []string{"exit_code", "stdout", "stderr", "stdout_truncated", "stderr_truncated"} {
		value, ok := fields[name]
		if !ok || string(value) == "null" {
			return false
		}
	}
	if len(fields) > 6 {
		return false
	}
	var value workflow.CommandResult
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&value) != nil {
		return false
	}
	if value.ExitCode < -1 || value.ExitCode > 255 || len(value.Stdout) > 64*1024 || len(value.Stderr) > 64*1024 {
		return false
	}
	return true
}
