package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

type Checkpoint struct {
	ID       string `json:"checkpoint_id"`
	Revision int64  `json:"revision"`
	Status   string `json:"status"`
	Current  bool   `json:"current"`
}

type checkpointContext struct {
	Graph    []byte
	Messages []string
	Status   string
}

func (s *Store) Checkpoints(ctx context.Context, id string) ([]Checkpoint, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil || !validID(id) {
		return nil, invalid("store and valid session ID are required")
	}
	state, err := readSession(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT checkpoint_id,revision,status FROM checkpoints WHERE session_id=? ORDER BY revision,checkpoint_id`, id)
	if err != nil {
		return nil, databaseError("list checkpoints", err)
	}
	defer rows.Close()
	result := []Checkpoint{}
	for rows.Next() {
		var item Checkpoint
		if err := rows.Scan(&item.ID, &item.Revision, &item.Status); err != nil {
			return nil, databaseError("read checkpoint", err)
		}
		item.Current = item.ID == state.CheckpointID
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, databaseError("iterate checkpoints", err)
	}
	return result, nil
}

func (s *Store) Rewind(ctx context.Context, id string, expected int64, checkpointID string) (Session, error) {
	if err := checkContext(ctx); err != nil {
		return Session{}, err
	}
	if s == nil || s.db == nil || !validID(id) || !validID(checkpointID) || expected < 0 {
		return Session{}, invalid("store, session, checkpoint, and revision are required")
	}
	lock, err := s.lockSessionID(id)
	if err != nil {
		return Session{}, err
	}
	defer lock.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, databaseError("begin rewind", err)
	}
	defer tx.Rollback()
	state, err := readSessionTx(ctx, tx, id)
	if err != nil {
		return Session{}, err
	}
	if state.Revision != expected {
		return Session{}, ErrConflict
	}
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT owner_token FROM sessions WHERE session_id=?`, id).Scan(&owner); err != nil {
		return Session{}, databaseError("read rewind owner", err)
	}
	if owner != "" {
		return Session{}, ErrConflict
	}
	var unresolved int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM action_journal WHERE session_id=? AND has_result=0`, id).Scan(&unresolved); err != nil {
		return Session{}, databaseError("check rewind actions", err)
	}
	if unresolved > 0 {
		return Session{}, ErrPending
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM action_journal WHERE session_id=? AND has_result=0`, id).Scan(&unresolved); err != nil {
		return Session{}, databaseError("check selected checkpoint actions", err)
	}
	if unresolved > 0 {
		return Session{}, ErrPending
	}
	var saved checkpointContext
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT graph,messages,status FROM checkpoints WHERE session_id=? AND checkpoint_id=?`, id, checkpointID).Scan(&saved.Graph, &raw, &saved.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, databaseError("read rewind checkpoint", err)
	}
	if err = json.Unmarshal(raw, &saved.Messages); err != nil {
		return Session{}, fmt.Errorf("decode checkpoint messages: %w", err)
	}
	var boundary int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM events WHERE session_id=?`, id).Scan(&boundary); err != nil {
		return Session{}, databaseError("read rewind event boundary", err)
	}
	newID, err := randomID()
	if err != nil {
		return Session{}, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE sessions SET revision=revision+1,checkpoint_id=?,status=? WHERE session_id=? AND revision=? AND owner_token=''`, newID, saved.Status, id, expected)
	if err != nil {
		return Session{}, databaseError("update rewind pointer", err)
	}
	count, err := res.RowsAffected()
	if err != nil {
		return Session{}, databaseError("check rewind pointer", err)
	}
	if count != 1 {
		return Session{}, ErrConflict
	}
	encoded, _ := json.Marshal(saved.Messages)
	if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoints(session_id,checkpoint_id,revision,graph,event_seq,messages,status) VALUES(?,?,?,?,?,?,?)`, id, newID, expected+1, saved.Graph, boundary, encoded, saved.Status); err != nil {
		return Session{}, databaseError("save rewind checkpoint", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoint_plans(session_id,checkpoint_id,workflow_version,steps,plan_response,plan_context)
		SELECT session_id,?,workflow_version,steps,plan_response,plan_context FROM checkpoint_plans WHERE session_id=? AND checkpoint_id=?`, newID, id, checkpointID); err != nil {
		return Session{}, databaseError("restore rewind checkpoint plan", err)
	}
	state.Revision++
	state.CheckpointID = newID
	state.Status = saved.Status
	data, _ := json.Marshal(map[string]any{"checkpoint_id": checkpointID, "restored_checkpoint_id": newID})
	if err := appendEventsTx(ctx, tx, state, []Event{{Type: "session_rewound", Data: data}}); err != nil {
		return Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return Session{}, databaseError("commit rewind", err)
	}
	return state, nil
}

func (s *Store) Fork(ctx context.Context, source string, expected int64, checkpointID, workDir string) (Session, error) {
	if err := checkContext(ctx); err != nil {
		return Session{}, err
	}
	if s == nil || s.db == nil || !validID(source) || !validID(checkpointID) || expected < 0 || strings.TrimSpace(workDir) == "" {
		return Session{}, invalid("store, source, checkpoint, revision, and work directory are required")
	}
	lock, err := s.lockSessionID(source)
	if err != nil {
		return Session{}, err
	}
	defer lock.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, databaseError("begin fork", err)
	}
	defer tx.Rollback()
	parent, err := readSessionTx(ctx, tx, source)
	if err != nil {
		return Session{}, err
	}
	if parent.Revision != expected {
		return Session{}, ErrConflict
	}
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT owner_token FROM sessions WHERE session_id=?`, source).Scan(&owner); err != nil {
		return Session{}, databaseError("read fork owner", err)
	}
	if owner != "" {
		return Session{}, ErrConflict
	}
	var unresolved int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM action_journal WHERE session_id=? AND has_result=0`, source).Scan(&unresolved); err != nil {
		return Session{}, databaseError("check fork actions", err)
	}
	if unresolved > 0 {
		return Session{}, ErrPending
	}
	var saved checkpointContext
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT graph,messages,status FROM checkpoints WHERE session_id=? AND checkpoint_id=?`, source, checkpointID).Scan(&saved.Graph, &raw, &saved.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, databaseError("read fork checkpoint", err)
	}
	if err = json.Unmarshal(raw, &saved.Messages); err != nil {
		return Session{}, fmt.Errorf("decode fork messages: %w", err)
	}
	id, err := randomID()
	if err != nil {
		return Session{}, err
	}
	cp, err := randomID()
	if err != nil {
		return Session{}, err
	}
	child := Session{ID: id, CheckpointID: cp, WorkflowVersion: parent.WorkflowVersion, Status: saved.Status, WorkDir: filepath.Clean(workDir)}
	if _, err = tx.ExecContext(ctx, `INSERT INTO sessions(session_id,revision,checkpoint_id,workflow_version,status,work_dir,owner_token) VALUES(?,0,?,?,?,?, '')`, id, cp, parent.WorkflowVersion, saved.Status, child.WorkDir); err != nil {
		return Session{}, databaseError("create fork session", err)
	}
	encoded, _ := json.Marshal(saved.Messages)
	if _, err = tx.ExecContext(ctx, `INSERT INTO checkpoints(session_id,checkpoint_id,revision,graph,event_seq,messages,status) VALUES(?,?,0,?,0,?,?)`, id, cp, saved.Graph, encoded, saved.Status); err != nil {
		return Session{}, databaseError("create fork checkpoint", err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO checkpoint_plans(session_id,checkpoint_id,workflow_version,steps,plan_response,plan_context)
		SELECT ?,?,workflow_version,steps,plan_response,plan_context FROM checkpoint_plans WHERE session_id=? AND checkpoint_id=?`, id, cp, source, checkpointID); err != nil {
		return Session{}, databaseError("copy fork checkpoint plan", err)
	}
	for _, message := range saved.Messages {
		data, _ := json.Marshal(map[string]string{"text": message})
		if err := appendEventsTx(ctx, tx, child, []Event{{Type: "message", Data: data}}); err != nil {
			return Session{}, err
		}
	}
	data, _ := json.Marshal(map[string]string{"source_session_id": source, "source_checkpoint_id": checkpointID})
	if err := appendEventsTx(ctx, tx, child, []Event{{Type: "session_forked", Data: data}}); err != nil {
		return Session{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE checkpoints SET event_seq=(SELECT COALESCE(MAX(seq),0) FROM events WHERE session_id=?) WHERE session_id=? AND checkpoint_id=?`, id, id, cp); err != nil {
		return Session{}, databaseError("set fork event boundary", err)
	}

	if err := tx.Commit(); err != nil {
		return Session{}, databaseError("commit fork", err)
	}
	return child, nil
}

func readCheckpointMessagesTx(ctx context.Context, tx *sql.Tx, sessionID, checkpointID string) ([]string, int64, error) {
	var raw []byte
	var horizon int64
	if err := tx.QueryRowContext(ctx, `SELECT event_seq,messages FROM checkpoints WHERE session_id=? AND checkpoint_id=?`, sessionID, checkpointID).Scan(&horizon, &raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, 0, ErrNotFound
		}
		return nil, 0, databaseError("read checkpoint messages", err)
	}
	messages := []string{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &messages); err != nil {
			return nil, 0, fmt.Errorf("decode checkpoint messages: %w", err)
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT data FROM events WHERE session_id=? AND seq>? AND event_type='message' ORDER BY seq`, sessionID, horizon)
	if err != nil {
		return nil, 0, databaseError("read messages after checkpoint", err)
	}
	defer rows.Close()
	for rows.Next() {
		var data []byte
		var item struct {
			Text string `json:"text"`
		}
		if err := rows.Scan(&data); err != nil {
			return nil, 0, databaseError("read message after checkpoint", err)
		}
		if err := json.Unmarshal(data, &item); err != nil {
			return nil, 0, fmt.Errorf("decode message after checkpoint: %w", err)
		}
		messages = append(messages, item.Text)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, databaseError("iterate messages after checkpoint", err)
	}
	var max int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM events WHERE session_id=?`, sessionID).Scan(&max); err != nil {
		return nil, 0, databaseError("read checkpoint event boundary", err)
	}
	return messages, max, nil
}
