package session

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

func timestampNow() int64 { return time.Now().UTC().UnixNano() }

// ListSessions returns summaries in reverse creation order. The cursor refers to
// the last row in the previous page, so new sessions do not shift later pages.
func (s *Store) ListSessions(ctx context.Context, limit int, cursor string) (SessionPage, error) {
	if err := checkContext(ctx); err != nil {
		return SessionPage{}, err
	}
	if s == nil || s.db == nil || limit < 1 || limit > 100 {
		return SessionPage{}, invalid("store and session page limit from 1 to 100 are required")
	}
	var after int64
	if cursor != "" {
		var err error
		after, err = decodeSessionCursor(cursor)
		if err != nil {
			return SessionPage{}, err
		}
	}
	query := `SELECT rowid, session_id, revision, checkpoint_id, workflow_version, status, work_dir, updated_at
		FROM sessions ORDER BY rowid DESC LIMIT ?`
	args := []any{limit + 1}
	if after > 0 {
		query = `SELECT rowid, session_id, revision, checkpoint_id, workflow_version, status, work_dir, updated_at
			FROM sessions WHERE rowid < ? ORDER BY rowid DESC LIMIT ?`
		args = []any{after, limit + 1}
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return SessionPage{}, databaseError("list sessions", err)
	}
	defer rows.Close()
	items := make([]SessionSummary, 0, limit+1)
	rowIDs := make([]int64, 0, limit+1)
	for rows.Next() {
		var rowID int64
		var item SessionSummary
		var updatedAt sql.NullInt64
		if err := rows.Scan(&rowID, &item.ID, &item.Revision, &item.CheckpointID, &item.WorkflowVersion, &item.Status, &item.WorkDir, &updatedAt); err != nil {
			return SessionPage{}, databaseError("read session summary", err)
		}
		if updatedAt.Valid {
			updated := time.Unix(0, updatedAt.Int64).UTC()
			item.UpdatedAt = &updated
		}
		items = append(items, item)
		rowIDs = append(rowIDs, rowID)
	}
	if err := rows.Err(); err != nil {
		return SessionPage{}, databaseError("iterate session summaries", err)
	}
	if err := rows.Close(); err != nil {
		return SessionPage{}, databaseError("close session summaries", err)
	}
	page := SessionPage{Items: items}
	if len(items) > limit {
		page.NextCursor = encodeSessionCursor(rowIDs[limit-1])
		page.Items = page.Items[:limit]
	}
	return page, nil
}

func encodeSessionCursor(rowID int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte("v1:" + strconv.FormatInt(rowID, 10)))
}

func decodeSessionCursor(cursor string) (int64, error) {
	if len(cursor) > 128 {
		return 0, invalid("session cursor is invalid")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, invalid("session cursor is invalid")
	}
	parts := strings.SplitN(string(decoded), ":", 2)
	if len(parts) != 2 || parts[0] != "v1" {
		return 0, invalid("session cursor is invalid")
	}
	rowID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || rowID <= 0 {
		return 0, invalid("session cursor is invalid")
	}
	return rowID, nil
}

// ReadEventPage returns a finite committed event batch and the state observed
// in the same read transaction. A zero limit is reserved for ReadEventBatch.
func (s *Store) ReadEventPage(ctx context.Context, id string, after int64, limit int) (Session, []Event, int64, error) {
	if limit < 1 || limit > 1000 {
		return Session{}, nil, after, invalid("event page limit from 1 to 1000 is required")
	}
	return s.readEventBatch(ctx, id, after, limit)
}

func (s *Store) readEventBatch(ctx context.Context, id string, after int64, limit int) (Session, []Event, int64, error) {
	if err := checkContext(ctx); err != nil {
		return Session{}, nil, after, err
	}
	if s == nil || s.db == nil || !validID(id) || after < 0 {
		return Session{}, nil, after, invalid("store, valid session ID, and nonnegative cursor are required")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Session{}, nil, after, databaseError("begin event batch read", err)
	}
	defer tx.Rollback()
	state, err := readSessionTx(ctx, tx, id)
	if err != nil {
		return Session{}, nil, after, err
	}
	query := `SELECT seq, session_id, workflow_version, event_type, node_id, step, data
		FROM events WHERE session_id = ? AND seq > ? ORDER BY seq ASC`
	args := []any{id, after}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return Session{}, nil, after, databaseError("query session event batch", err)
	}
	events := make([]Event, 0)
	cursor := after
	for rows.Next() {
		var event Event
		var nodeID sql.NullString
		var data []byte
		if err := rows.Scan(&event.Seq, &event.SessionID, &event.WorkflowVersion, &event.Type, &nodeID, &event.Step, &data); err != nil {
			rows.Close()
			return Session{}, nil, after, databaseError("read session event batch", err)
		}
		if nodeID.Valid {
			event.NodeID = nodeID.String
		}
		if data != nil {
			event.Data = json.RawMessage(safeDiagnosticData(event.Type, bytes.Clone(data)))
		}
		events = append(events, event)
		cursor = event.Seq
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return Session{}, nil, after, databaseError("iterate session event batch", err)
	}
	if err := rows.Close(); err != nil {
		return Session{}, nil, after, databaseError("close session event batch", err)
	}
	if err := tx.Commit(); err != nil {
		return Session{}, nil, after, databaseError("commit event batch read", err)
	}
	return state, events, cursor, nil
}
