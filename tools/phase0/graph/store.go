package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Session struct {
	ID              string       `json:"id"`
	WorkflowVersion string       `json:"workflow_version"`
	Prompt          string       `json:"prompt"`
	TotalSteps      int          `json:"total_steps"`
	BaseCompleted   int          `json:"base_completed_steps"`
	Status          string       `json:"status"`
	ForkedFrom      string       `json:"forked_from,omitempty"`
	Spec            WorkflowSpec `json:"-"`
}

type Event struct {
	Sequence int64  `json:"sequence"`
	Type     string `json:"type"`
	Node     string `json:"node"`
	Step     int    `json:"step"`
	Prompt   string `json:"prompt"`
	Detail   string `json:"detail,omitempty"`
}

type RunResult struct {
	SessionID      string `json:"session"`
	Status         string `json:"status"`
	CompletedSteps int    `json:"completed_steps"`
	ProcessID      int    `json:"process_id"`
	InstanceID     string `json:"process_instance"`
}

func openDatabase(path string) (*sql.DB, error) {
	if path == "" {
		return nil, errors.New("database path is empty")
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	db, err := sql.Open("sqlite", absPath)
	if err != nil {
		return nil, fmt.Errorf("open SQLite database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping SQLite database: %w", err)
	}
	for _, statement := range []string{
		"PRAGMA busy_timeout = 5000",
		"PRAGMA foreign_keys = ON",
		"PRAGMA journal_mode = WAL",
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("configure SQLite database: %w", err)
		}
	}
	if err := ensureSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func ensureSchema(ctx context.Context, db *sql.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS checkpoint_store (
			checkpoint_id TEXT PRIMARY KEY,
			checkpoint BLOB NOT NULL,
			written_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS workflow_versions (
			version TEXT PRIMARY KEY,
			spec_json TEXT NOT NULL,
			published_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS active_workflow (
			singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
			version TEXT NOT NULL REFERENCES workflow_versions(version)
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			id TEXT PRIMARY KEY,
			workflow_version TEXT NOT NULL,
			prompt TEXT NOT NULL,
			total_steps INTEGER NOT NULL,
			base_completed_steps INTEGER NOT NULL DEFAULT 0,
			spec_json TEXT NOT NULL,
			status TEXT NOT NULL,
			forked_from TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS events (
			session_id TEXT NOT NULL REFERENCES sessions(id),
			sequence INTEGER NOT NULL,
			event_type TEXT NOT NULL,
			node TEXT NOT NULL,
			step INTEGER NOT NULL,
			prompt TEXT NOT NULL,
			detail TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (session_id, sequence)
		)`,
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("initialize probe schema: %w", err)
		}
	}
	return nil
}

func sqliteVersion(ctx context.Context, db *sql.DB) (string, error) {
	var version string
	if err := db.QueryRowContext(ctx, "SELECT sqlite_version()").Scan(&version); err != nil {
		return "", fmt.Errorf("read SQLite runtime version: %w", err)
	}
	return version, nil
}

func insertSession(ctx context.Context, db *sql.DB, sessionID string, spec WorkflowSpec, forkedFrom string, status string) error {
	specJSON, err := json.Marshal(spec)
	if err != nil {
		return fmt.Errorf("encode workflow snapshot: %w", err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx, `INSERT INTO sessions
		(id, workflow_version, prompt, total_steps, spec_json, status, forked_from, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, spec.Version, spec.Prompt, spec.TotalSteps, string(specJSON), status, nullableString(forkedFrom), now, now); err != nil {
		return fmt.Errorf("insert session %q: %w", sessionID, err)
	}
	return nil
}

func loadSession(ctx context.Context, db *sql.DB, sessionID string) (Session, error) {
	var session Session
	var specJSON string
	var forkedFrom sql.NullString
	err := db.QueryRowContext(ctx, `SELECT id, workflow_version, prompt, total_steps, base_completed_steps, spec_json, status, forked_from
		FROM sessions WHERE id = ?`, sessionID).Scan(
		&session.ID, &session.WorkflowVersion, &session.Prompt, &session.TotalSteps,
		&session.BaseCompleted, &specJSON, &session.Status, &forkedFrom)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, fmt.Errorf("session %q not found", sessionID)
	}
	if err != nil {
		return Session{}, fmt.Errorf("load session %q: %w", sessionID, err)
	}
	if err := json.Unmarshal([]byte(specJSON), &session.Spec); err != nil {
		return Session{}, fmt.Errorf("decode workflow snapshot for session %q: %w", sessionID, err)
	}
	if forkedFrom.Valid {
		session.ForkedFrom = forkedFrom.String
	}
	return session, nil
}

func updateSessionStatus(ctx context.Context, db *sql.DB, sessionID, status string) error {
	result, err := db.ExecContext(ctx, `UPDATE sessions SET status = ?, updated_at = ? WHERE id = ?`,
		status, time.Now().UTC().Format(time.RFC3339Nano), sessionID)
	if err != nil {
		return fmt.Errorf("update session %q status: %w", sessionID, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check session status update: %w", err)
	}
	if rows != 1 {
		return fmt.Errorf("session %q not found while updating status", sessionID)
	}
	return nil
}

func recordEvent(ctx context.Context, db *sql.DB, sessionID, eventType, node string, step int, prompt, detail string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin event transaction: %w", err)
	}
	defer tx.Rollback()
	var sequence int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence), 0) + 1 FROM events WHERE session_id = ?`, sessionID).Scan(&sequence); err != nil {
		return fmt.Errorf("allocate event sequence: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO events
		(session_id, sequence, event_type, node, step, prompt, detail, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, sequence, eventType, node, step, prompt, detail, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("write event %q for session %q: %w", eventType, sessionID, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit event %q: %w", eventType, err)
	}
	return nil
}

func readEvents(ctx context.Context, db *sql.DB, sessionID string) ([]Event, error) {
	rows, err := db.QueryContext(ctx, `SELECT sequence, event_type, node, step, prompt, detail
		FROM events WHERE session_id = ? ORDER BY sequence`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("query events for session %q: %w", sessionID, err)
	}
	defer rows.Close()
	var events []Event
	for rows.Next() {
		var event Event
		if err := rows.Scan(&event.Sequence, &event.Type, &event.Node, &event.Step, &event.Prompt, &event.Detail); err != nil {
			return nil, fmt.Errorf("read event for session %q: %w", sessionID, err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate events for session %q: %w", sessionID, err)
	}
	return events, nil
}

func completedStepCount(ctx context.Context, db *sql.DB, sessionID string) (int, error) {
	var count int
	if err := db.QueryRowContext(ctx, `SELECT s.base_completed_steps + COUNT(e.sequence)
		FROM sessions s LEFT JOIN events e ON e.session_id = s.id AND e.event_type = 'step_completed'
		WHERE s.id = ? GROUP BY s.id`, sessionID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count completed steps for session %q: %w", sessionID, err)
	}
	return count, nil
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

type sqliteCheckpointStore struct {
	db *sql.DB
}

func (s sqliteCheckpointStore) Get(ctx context.Context, key string) ([]byte, bool, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT checkpoint FROM checkpoint_store WHERE checkpoint_id = ?`, key).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("get checkpoint %q: %w", key, err)
	}
	return data, true, nil
}

func (s sqliteCheckpointStore) Set(ctx context.Context, key string, value []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO checkpoint_store (checkpoint_id, checkpoint, written_at)
		VALUES (?, ?, ?) ON CONFLICT(checkpoint_id) DO UPDATE SET checkpoint = excluded.checkpoint, written_at = excluded.written_at`,
		key, value, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("set checkpoint %q: %w", key, err)
	}
	return nil
}

func checkpointBytes(ctx context.Context, db *sql.DB, checkpointID string) ([]byte, error) {
	data, exists, err := (sqliteCheckpointStore{db: db}).Get(ctx, checkpointID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("checkpoint %q not found", checkpointID)
	}
	return data, nil
}

type memoryCheckpointStore struct {
	mu     sync.RWMutex
	values map[string][]byte
}

func newMemoryCheckpointStore() *memoryCheckpointStore {
	return &memoryCheckpointStore{values: make(map[string][]byte)}
}

func (s *memoryCheckpointStore) Get(_ context.Context, key string) ([]byte, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	value, ok := s.values[key]
	return append([]byte(nil), value...), ok, nil
}

func (s *memoryCheckpointStore) Set(_ context.Context, key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = append([]byte(nil), value...)
	return nil
}
