package session

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Advance is one fenced attempt to move a session from its current revision.
// Close releases the OS lock while deliberately leaving its owner token in
// SQLite so an abandoned attempt cannot be mistaken for a clean session.
type Advance struct {
	Session        Session
	Checkpoint     []byte
	Messages       []string
	MessageSources []int64
	Context        []byte
	messageSeq     int64
	Plan           []PlanStep
	PlanResponse   string
	PlanContext    string

	store     *Store
	base      Session
	token     string
	lock      *sessionFile
	mu        sync.Mutex
	closed    bool
	committed bool
}

// PlanStep stores an accepted workflow step without importing workflow.
type PlanStep struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// SavePlan durably records an accepted plan and its source responses before
// the workflow can execute a step.
func (a *Advance) SavePlan(ctx context.Context, plan []PlanStep, response, planContext string) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.active() {
		return ErrConflict
	}
	encoded, err := json.Marshal(plan)
	if err != nil {
		return fmt.Errorf("encode accepted plan: %w", err)
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return databaseError("begin plan persistence", err)
	}
	defer tx.Rollback()
	if err := a.assertOwnerTx(ctx, tx); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO checkpoint_plans(session_id, checkpoint_id, workflow_version, steps, plan_response, plan_context)
		VALUES(?, ?, ?, ?, ?, ?) ON CONFLICT(session_id,checkpoint_id) DO UPDATE SET workflow_version=excluded.workflow_version,
		steps=excluded.steps, plan_response=excluded.plan_response, plan_context=excluded.plan_context`,
		a.base.ID, a.base.CheckpointID, a.base.WorkflowVersion, encoded, response, planContext)
	if err != nil {
		return databaseError("persist session plan", err)
	}
	if err := tx.Commit(); err != nil {
		return databaseError("commit session plan", err)
	}
	a.Plan, a.PlanResponse, a.PlanContext = append([]PlanStep(nil), plan...), response, planContext
	return nil
}

func readPlanTx(ctx context.Context, tx *sql.Tx, id, version string) ([]PlanStep, string, string, error) {
	var raw []byte
	var storedVersion, response, contextText string
	var checkpointID string
	err := tx.QueryRowContext(ctx, `SELECT checkpoint_id FROM sessions WHERE session_id=?`, id).Scan(&checkpointID)
	if err != nil {
		return nil, "", "", databaseError("read plan checkpoint", err)
	}
	err = tx.QueryRowContext(ctx, `SELECT workflow_version, steps, plan_response, plan_context FROM checkpoint_plans WHERE session_id=? AND checkpoint_id=?`, id, checkpointID).
		Scan(&storedVersion, &raw, &response, &contextText)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", "", nil
	}
	if err != nil {
		return nil, "", "", databaseError("read session plan", err)
	}
	if storedVersion != version {
		return nil, "", "", invalid("saved plan belongs to a different workflow version")
	}
	var plan []PlanStep
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &plan); err != nil {
			return nil, "", "", fmt.Errorf("decode saved plan: %w", err)
		}
	}
	return plan, response, contextText, nil
}

// Claim obtains the nonblocking per-session OS lock and installs a new durable
// owner token after checking the expected revision and current status.
func (s *Store) Claim(ctx context.Context, id string, expected int64) (*Advance, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil || !validID(id) || expected < 0 {
		return nil, invalid("store, valid session ID, and nonnegative revision are required")
	}
	lock, err := s.lockSessionID(id)
	if err != nil {
		return nil, err
	}
	keepLock := false
	defer func() {
		if !keepLock {
			_ = lock.Close()
		}
	}()
	token, err := randomToken()
	if err != nil {
		return nil, fmt.Errorf("generate session owner token: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, databaseError("begin session claim", err)
	}
	defer tx.Rollback()
	current, err := readSessionTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if current.Revision != expected {
		return nil, ErrConflict
	}
	switch current.Status {
	case "failed", "completed":
		return nil, invalid("terminal session cannot be advanced")
	case "pending_confirmation":
		return nil, ErrPending
	case "ready", "paused":
	default:
		return nil, invalid("session has an unsupported status")
	}
	if current.Clarification != nil {
		return nil, ErrClarificationRequired
	}
	result, err := tx.ExecContext(ctx, `UPDATE sessions SET owner_token = ?
		WHERE session_id = ? AND revision = ?`, token, id, expected)
	if err != nil {
		return nil, databaseError("install session owner token", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return nil, databaseError("check session claim", err)
	}
	if rows != 1 {
		return nil, ErrConflict
	}
	checkpoint, err := readCheckpointTx(ctx, tx, id, current.CheckpointID)
	if err != nil {
		return nil, err
	}
	messages, messageSources, messageSeq, err := readCheckpointMessagesTx(ctx, tx, id, current.CheckpointID)
	if err != nil {
		return nil, err
	}
	contextData, err := readCheckpointContextTx(ctx, tx, id, current.CheckpointID)
	if err != nil {
		return nil, err
	}
	plan, response, planContext, err := readPlanTx(ctx, tx, id, current.WorkflowVersion)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, databaseError("commit session claim", err)
	}
	advance := &Advance{
		Session:        current,
		Checkpoint:     checkpoint,
		Messages:       messages,
		MessageSources: messageSources,
		Context:        contextData,
		messageSeq:     messageSeq,
		store:          s,
		base:           current,
		token:          token,
		lock:           lock,
	}
	advance.Plan, advance.PlanResponse, advance.PlanContext = plan, response, planContext
	keepLock = true
	return advance, nil
}

// Close releases the OS lock. The owner token remains durable for fencing until
// a later Claim replaces it after obtaining that lock.
func (a *Advance) Close() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	return a.releaseLock()
}

// Action durably records an external-action intent before allowing the caller
// to launch it. A known result is returned without relaunching; an unresolved
// intent requires confirmation.
func (a *Advance) Action(ctx context.Context, key string) ([]byte, bool, error) {
	if err := checkContext(ctx); err != nil {
		return nil, false, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.active() {
		return nil, false, ErrConflict
	}
	if strings.TrimSpace(key) == "" {
		return nil, false, invalid("action key is required")
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, databaseError("begin action lookup", err)
	}
	defer tx.Rollback()
	if err := a.assertOwnerTx(ctx, tx); err != nil {
		return nil, false, err
	}
	var result []byte
	var hasResult, retryAuthorized int
	var resultType string
	err = tx.QueryRowContext(ctx, `SELECT result, has_result, typeof(result), retry_authorized FROM action_journal
		WHERE session_id = ? AND initial_checkpoint_id = ? AND action_key = ?`,
		a.base.ID, a.base.CheckpointID, key).Scan(&result, &hasResult, &resultType, &retryAuthorized)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO action_journal
			(session_id, initial_checkpoint_id, action_key, result, has_result)
			VALUES(?, ?, ?, NULL, 0)`, a.base.ID, a.base.CheckpointID, key); err != nil {
			return nil, false, databaseError("record action intent", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, false, databaseError("commit action intent", err)
		}
		return nil, true, nil
	}
	if err != nil {
		return nil, false, databaseError("read action result", err)
	}
	if hasResult == 0 || resultType == "null" {
		if retryAuthorized != 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE action_journal SET retry_authorized=0 WHERE session_id=? AND initial_checkpoint_id=? AND action_key=? AND has_result=0 AND retry_authorized=1`, a.base.ID, a.base.CheckpointID, key); err != nil {
				return nil, false, databaseError("consume action retry authorization", err)
			}
			if err := tx.Commit(); err != nil {
				return nil, false, databaseError("commit action retry authorization", err)
			}
			return nil, true, nil
		}
		return nil, false, ErrPending
	}
	if result == nil {
		result = []byte{}
	}
	if err := tx.Commit(); err != nil {
		return nil, false, databaseError("commit action result lookup", err)
	}
	return bytes.Clone(result), false, nil
}

// SaveAction durably records a non-nil result for an existing action intent.
// Repeating the same result is idempotent; replacing a known result is fenced.
func (a *Advance) SaveAction(ctx context.Context, key string, result []byte) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.active() {
		return ErrConflict
	}
	if strings.TrimSpace(key) == "" || result == nil {
		return invalid("action key and non-nil result are required")
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return databaseError("begin action result save", err)
	}
	defer tx.Rollback()
	if err := a.assertOwnerTx(ctx, tx); err != nil {
		return err
	}
	var oldResult []byte
	var hasResult int
	var resultType string
	err = tx.QueryRowContext(ctx, `SELECT result, has_result, typeof(result) FROM action_journal
		WHERE session_id = ? AND initial_checkpoint_id = ? AND action_key = ?`,
		a.base.ID, a.base.CheckpointID, key).Scan(&oldResult, &hasResult, &resultType)
	if errors.Is(err, sql.ErrNoRows) {
		return invalid("action intent must be recorded before its result")
	}
	if err != nil {
		return databaseError("read action intent", err)
	}
	if hasResult != 0 {
		if resultType != "null" && bytes.Equal(oldResult, result) {
			if err := tx.Commit(); err != nil {
				return databaseError("commit idempotent action result", err)
			}
			return nil
		}
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `UPDATE action_journal SET result = ?, has_result = 1
		WHERE session_id = ? AND initial_checkpoint_id = ? AND action_key = ? AND has_result = 0`,
		result, a.base.ID, a.base.CheckpointID, key); err != nil {
		return databaseError("save action result", err)
	}
	if err := tx.Commit(); err != nil {
		return databaseError("commit action result", err)
	}
	return nil
}

// Commit atomically advances the session state and appends events. Failures and
// pending confirmation retain the previous checkpoint; pauses and completion
// create a new checkpoint, with nil graph bytes permitted on completion.
func (a *Advance) Commit(ctx context.Context, status string, checkpoint []byte, events []Event) (Session, error) {
	return a.CommitWithContext(ctx, status, checkpoint, a.Context, events)
}

// CommitWithContext stores explicit message provenance with a new graph checkpoint.
func (a *Advance) CommitWithContext(ctx context.Context, status string, checkpoint, contextData []byte, events []Event) (Session, error) {
	return a.commit(ctx, status, checkpoint, contextData, events, false)
}

// CommitClarification retains the base checkpoint so known action results can
// be reused after the user answers.
func (a *Advance) CommitClarification(ctx context.Context, nodeID string, step int, question string) (Session, error) {
	event := Event{Type: "clarification_requested", NodeID: nodeID, Step: step, Data: inputData(inputEvent{Text: question, Scope: "workflow"})}
	return a.commit(ctx, a.Session.Status, nil, nil, []Event{event}, true)
}

func (a *Advance) commit(ctx context.Context, status string, checkpoint, contextData []byte, events []Event, waiting bool) (Session, error) {
	if err := checkContext(ctx); err != nil {
		return Session{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.active() {
		return Session{}, ErrConflict
	}
	if !waiting && status != "paused" && status != "completed" && status != "failed" && status != "pending_confirmation" {
		return Session{}, invalid("commit status must be paused, completed, failed, or pending_confirmation")
	}
	if !waiting && status == "paused" && len(checkpoint) == 0 {
		return Session{}, invalid("paused sessions require graph checkpoint bytes")
	}
	newCheckpoint := !waiting && (status == "paused" || status == "completed")
	checkpointID := a.base.CheckpointID
	if newCheckpoint {
		var err error
		checkpointID, err = randomID()
		if err != nil {
			return Session{}, fmt.Errorf("generate checkpoint ID: %w", err)
		}
	}
	tx, err := a.store.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, databaseError("begin advance commit", err)
	}
	defer tx.Rollback()
	if err := a.assertOwnerTx(ctx, tx); err != nil {
		return Session{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE sessions
		SET revision = revision + 1, checkpoint_id = ?, status = ?, owner_token = '', updated_at = ?
		WHERE session_id = ? AND revision = ? AND checkpoint_id = ? AND owner_token = ?`,
		checkpointID, status, timestampNow(), a.base.ID, a.base.Revision, a.base.CheckpointID, a.token)
	if err != nil {
		return Session{}, databaseError("update session state", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return Session{}, databaseError("check session state update", err)
	}
	if rows != 1 {
		return Session{}, ErrConflict
	}
	if newCheckpoint {
		messages, err := json.Marshal(a.Messages)
		if err != nil {
			return Session{}, fmt.Errorf("encode checkpoint messages: %w", err)
		}
		if len(contextData) == 0 {
			contextData = []byte("[]")
		}
		if !json.Valid(contextData) {
			return Session{}, invalid("checkpoint context must be valid JSON")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoints(session_id, checkpoint_id, revision, graph, event_seq, messages, context, status)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?)`, a.base.ID, checkpointID, a.base.Revision+1, checkpoint, a.messageSeq, messages, contextData, status); err != nil {
			return Session{}, databaseError("insert session checkpoint", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoint_plans(session_id,checkpoint_id,workflow_version,steps,plan_response,plan_context)
			SELECT session_id,?,workflow_version,steps,plan_response,plan_context FROM checkpoint_plans WHERE session_id=? AND checkpoint_id=?
			ON CONFLICT(session_id,checkpoint_id) DO NOTHING`, checkpointID, a.base.ID, a.base.CheckpointID); err != nil {
			return Session{}, databaseError("copy checkpoint plan", err)
		}
	}
	committed := a.base
	committed.Revision++
	committed.CheckpointID = checkpointID
	committed.Status = status
	if err := appendEventsTx(ctx, tx, committed, events); err != nil {
		return Session{}, err
	}
	if waiting {
		var err error
		committed.Clarification, err = readClarification(ctx, tx, committed.ID)
		if err != nil {
			return Session{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Session{}, databaseError("commit session advance", err)
	}
	a.Session = committed
	a.base = committed
	a.committed = true
	if err := a.releaseLock(); err != nil {
		return committed, fmt.Errorf("session commit succeeded but releasing its OS lock failed: %w", err)
	}
	return committed, nil
}

func (a *Advance) active() bool {
	return a != nil && a.store != nil && !a.closed && !a.committed
}

func (a *Advance) assertOwnerTx(ctx context.Context, tx *sql.Tx) error {
	var token string
	var revision int64
	var checkpointID string
	err := tx.QueryRowContext(ctx, `SELECT owner_token, revision, checkpoint_id FROM sessions WHERE session_id = ?`, a.base.ID).
		Scan(&token, &revision, &checkpointID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return databaseError("verify session owner", err)
	}
	if token != a.token || revision != a.base.Revision || checkpointID != a.base.CheckpointID {
		return ErrConflict
	}
	return nil
}

func (a *Advance) releaseLock() error {
	if a.lock == nil {
		return nil
	}
	lock := a.lock
	a.lock = nil
	return lock.Close()
}

func readCheckpointTx(ctx context.Context, tx *sql.Tx, sessionID, checkpointID string) ([]byte, error) {
	var data []byte
	err := tx.QueryRowContext(ctx, `SELECT graph FROM checkpoints WHERE session_id = ? AND checkpoint_id = ?`, sessionID, checkpointID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("checkpoint %q: %w", checkpointID, ErrNotFound)
	}
	if err != nil {
		return nil, databaseError("read session checkpoint", err)
	}
	return bytes.Clone(data), nil
}

func readMessagesTx(ctx context.Context, tx *sql.Tx, sessionID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT data FROM events WHERE session_id = ? AND event_type = 'message' ORDER BY seq`, sessionID)
	if err != nil {
		return nil, databaseError("read session messages", err)
	}
	defer rows.Close()
	messages := make([]string, 0)
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, databaseError("read session message", err)
		}
		var message struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(data, &message); err != nil {
			return nil, fmt.Errorf("decode persisted session message: %w", err)
		}
		messages = append(messages, message.Text)
	}
	if err := rows.Err(); err != nil {
		return nil, databaseError("iterate session messages", err)
	}
	return messages, nil
}

func randomToken() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}
