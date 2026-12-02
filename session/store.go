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
	"net/url"
	"os"
	"path/filepath"
	"strings"

	sqlite "modernc.org/sqlite"
)

var (
	ErrInvalid  = errors.New("invalid request")
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("revision or ownership conflict")
	ErrPending  = errors.New("external action result is pending confirmation")
)

// Session is the public, durable session state. WorkDir is intentionally omitted
// from JSON because it is local execution context rather than a result field.
type Session struct {
	ID              string `json:"session_id"`
	Revision        int64  `json:"revision"`
	CheckpointID    string `json:"checkpoint_id"`
	WorkflowVersion string `json:"workflow_version"`
	Status          string `json:"status"`
	Diagnostic      string `json:"diagnostic,omitempty"`
	WorkDir         string `json:"-"`
}

// Event is one ordered, durable session event.
type Event struct {
	Seq             int64           `json:"seq"`
	SessionID       string          `json:"session_id"`
	WorkflowVersion string          `json:"workflow_version"`
	Type            string          `json:"type"`
	NodeID          string          `json:"node_id,omitempty"`
	Step            int             `json:"step,omitempty"`
	Data            json.RawMessage `json:"data,omitempty"`
}

// Store owns one SQLite database and the directory used for per-session OS locks.
type Store struct {
	db       *sql.DB
	locksDir string
}

// Open opens or initializes a version-1 session database. SQLite's immediate
// transactions serialize migration setup across independent processes.
func Open(ctx context.Context, path string) (*Store, error) {
	if ctx == nil {
		return nil, invalid("context is nil")
	}
	canonicalPath, err := canonicalDatabasePath(path)
	if err != nil {
		return nil, err
	}
	if err := validateDatabaseIdentity(canonicalPath); err != nil {
		return nil, err
	}
	locksDir := canonicalPath + ".locks"
	if err := os.MkdirAll(locksDir, 0o700); err != nil {
		return nil, fmt.Errorf("create session lock directory: %w", err)
	}

	dbURL := url.URL{Scheme: "file", Path: canonicalPath}
	query := url.Values{}
	query.Add("_pragma", "busy_timeout(10000)")
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "journal_mode(WAL)")
	query.Set("_txlock", "immediate")
	dbURL.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", dbURL.String())
	if err != nil {
		return nil, fmt.Errorf("open SQLite session store: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	store := &Store{db: db, locksDir: locksDir}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping SQLite session store: %w", err)
	}
	if err := store.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// Close closes the underlying database connection pool.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Publish stores an immutable workflow definition and atomically makes its
// version active. Repeating an identical publish is safe and idempotent.
func (s *Store) Publish(ctx context.Context, version string, definition []byte) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if s == nil || s.db == nil || strings.TrimSpace(version) == "" || definition == nil {
		return invalid("store, version, and definition are required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return databaseError("begin workflow publish", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_snapshots(version, definition)
		VALUES(?, ?) ON CONFLICT(version) DO NOTHING`, version, definition); err != nil {
		return databaseError("store workflow snapshot", err)
	}
	var stored []byte
	if err := tx.QueryRowContext(ctx, `SELECT definition FROM workflow_snapshots WHERE version = ?`, version).Scan(&stored); err != nil {
		return databaseError("read workflow snapshot", err)
	}
	if !bytes.Equal(stored, definition) {
		return fmt.Errorf("workflow version %q already has a different definition: %w", version, ErrConflict)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE store_state SET active_version = ? WHERE singleton = 1`, version); err != nil {
		return databaseError("activate workflow snapshot", err)
	}
	if err := tx.Commit(); err != nil {
		return databaseError("commit workflow publish", err)
	}
	return nil
}

// ReadSnapshot returns a copy of the immutable definition stored for version.
func (s *Store) ReadSnapshot(ctx context.Context, version string) ([]byte, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil || strings.TrimSpace(version) == "" {
		return nil, invalid("store and version are required")
	}
	var definition []byte
	err := s.db.QueryRowContext(ctx, `SELECT definition FROM workflow_snapshots WHERE version = ?`, version).Scan(&definition)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("workflow version %q: %w", version, ErrNotFound)
	}
	if err != nil {
		return nil, databaseError("read workflow snapshot", err)
	}
	return bytes.Clone(definition), nil
}

// Create atomically binds a new session to the currently active workflow and
// creates its explicit revision-zero checkpoint with no Eino graph bytes.
func (s *Store) Create(ctx context.Context, workDir string) (Session, error) {
	if err := checkContext(ctx); err != nil {
		return Session{}, err
	}
	if s == nil || s.db == nil || strings.TrimSpace(workDir) == "" {
		return Session{}, invalid("store and work directory are required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, databaseError("begin session creation", err)
	}
	defer tx.Rollback()
	var active sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT active_version FROM store_state WHERE singleton = 1`).Scan(&active); err != nil {
		return Session{}, databaseError("read active workflow version", err)
	}
	if !active.Valid || active.String == "" {
		return Session{}, fmt.Errorf("no workflow version is active: %w", ErrInvalid)
	}
	id, err := randomID()
	if err != nil {
		return Session{}, fmt.Errorf("generate session ID: %w", err)
	}
	checkpointID, err := randomID()
	if err != nil {
		return Session{}, fmt.Errorf("generate initial checkpoint ID: %w", err)
	}
	created := Session{
		ID:              id,
		Revision:        0,
		CheckpointID:    checkpointID,
		WorkflowVersion: active.String,
		Status:          "ready",
		WorkDir:         workDir,
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sessions
		(session_id, revision, checkpoint_id, workflow_version, status, work_dir, owner_token)
		VALUES(?, 0, ?, ?, 'ready', ?, '')`, id, checkpointID, active.String, workDir); err != nil {
		return Session{}, databaseError("insert session", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoints(session_id, checkpoint_id, revision, graph)
		VALUES(?, ?, 0, NULL)`, id, checkpointID); err != nil {
		return Session{}, databaseError("insert initial checkpoint", err)
	}
	initialData, err := json.Marshal(struct {
		CheckpointID string `json:"checkpoint_id"`
	}{checkpointID})
	if err != nil {
		return Session{}, fmt.Errorf("encode session-created event: %w", err)
	}
	if err := appendEventsTx(ctx, tx, created, []Event{{Type: "session_created", Data: initialData}}); err != nil {
		return Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return Session{}, databaseError("commit session creation", err)
	}
	return created, nil
}

// Status returns the latest public metadata for a session.
func (s *Store) Status(ctx context.Context, id string) (Session, error) {
	if err := checkContext(ctx); err != nil {
		return Session{}, err
	}
	if s == nil || s.db == nil || !validID(id) {
		return Session{}, invalid("store and valid session ID are required")
	}
	return readSession(ctx, s.db, id)
}

// Append adds a message and its event while incrementing the session revision
// in one transaction. An unresolved owner token fences interrupted history.
func (s *Store) Append(ctx context.Context, id string, expected int64, text string) (Session, error) {
	if err := checkContext(ctx); err != nil {
		return Session{}, err
	}
	if s == nil || s.db == nil || !validID(id) || expected < 0 || text == "" {
		return Session{}, invalid("store, valid session ID, nonnegative revision, and message text are required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, databaseError("begin message append", err)
	}
	defer tx.Rollback()
	current, err := readSessionTx(ctx, tx, id)
	if err != nil {
		return Session{}, err
	}
	if current.Revision != expected {
		return Session{}, ErrConflict
	}
	if current.Status == "pending_confirmation" {
		return Session{}, ErrPending
	}
	if current.Status == "failed" || current.Status == "completed" {
		return Session{}, invalid("terminal session cannot accept messages")
	}
	if current.Status != "ready" && current.Status != "paused" {
		return Session{}, invalid("session has an unsupported status")
	}
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT owner_token FROM sessions WHERE session_id = ?`, id).Scan(&owner); err != nil {
		return Session{}, databaseError("read session owner", err)
	}
	if owner != "" {
		return Session{}, ErrConflict
	}
	data, err := json.Marshal(struct {
		Text string `json:"text"`
	}{text})
	if err != nil {
		return Session{}, fmt.Errorf("encode message event: %w", err)
	}
	updated, err := updateRevisionTx(ctx, tx, id, expected, `owner_token = ''`)
	if err != nil {
		return Session{}, err
	}
	if err := appendEventsTx(ctx, tx, updated, []Event{{Type: "message", Data: data}}); err != nil {
		return Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return Session{}, databaseError("commit message append", err)
	}
	return updated, nil
}

// Events returns events whose sequence is strictly greater than after.
func (s *Store) Events(ctx context.Context, id string, after int64) ([]Event, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil || !validID(id) || after < 0 {
		return nil, invalid("store, valid session ID, and nonnegative cursor are required")
	}
	if _, err := readSession(ctx, s.db, id); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT seq, session_id, workflow_version, event_type, node_id, step, data
		FROM events WHERE session_id = ? AND seq > ? ORDER BY seq ASC`, id, after)
	if err != nil {
		return nil, databaseError("query session events", err)
	}
	defer rows.Close()
	events := make([]Event, 0)
	for rows.Next() {
		var event Event
		var nodeID sql.NullString
		var data []byte
		if err := rows.Scan(&event.Seq, &event.SessionID, &event.WorkflowVersion, &event.Type, &nodeID, &event.Step, &data); err != nil {
			return nil, databaseError("read session event", err)
		}
		if nodeID.Valid {
			event.NodeID = nodeID.String
		}
		if data != nil {
			event.Data = json.RawMessage(bytes.Clone(data))
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, databaseError("iterate session events", err)
	}
	return events, nil
}

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return databaseError("begin session schema migration", err)
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return databaseError("read session schema version", err)
	}
	if version > 2 {
		return fmt.Errorf("session database schema version %d is newer than supported version 2", version)
	}
	if version == 2 {
		if err := tx.Commit(); err != nil {
			return databaseError("finish session schema check", err)
		}
		return nil
	}
	statements := []string{
		`CREATE TABLE IF NOT EXISTS workflow_snapshots (
			version TEXT PRIMARY KEY,
			definition BLOB NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS store_state (
			singleton INTEGER PRIMARY KEY CHECK(singleton = 1),
			active_version TEXT REFERENCES workflow_snapshots(version)
		)`,
		`INSERT OR IGNORE INTO store_state(singleton, active_version) VALUES(1, NULL)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			session_id TEXT PRIMARY KEY CHECK(length(session_id) = 32),
			revision INTEGER NOT NULL CHECK(revision >= 0),
			checkpoint_id TEXT NOT NULL,
			workflow_version TEXT NOT NULL REFERENCES workflow_snapshots(version),
			status TEXT NOT NULL CHECK(status IN ('ready', 'paused', 'completed', 'failed', 'pending_confirmation')),
			work_dir TEXT NOT NULL,
			owner_token TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS checkpoints (
			session_id TEXT NOT NULL REFERENCES sessions(session_id),
			checkpoint_id TEXT NOT NULL,
			revision INTEGER NOT NULL CHECK(revision >= 0),
			graph BLOB,
			PRIMARY KEY(session_id, checkpoint_id)
		)`,
		`CREATE TABLE IF NOT EXISTS events (
			session_id TEXT NOT NULL REFERENCES sessions(session_id),
			seq INTEGER NOT NULL CHECK(seq > 0),
			workflow_version TEXT NOT NULL REFERENCES workflow_snapshots(version),
			event_type TEXT NOT NULL,
			node_id TEXT,
			step INTEGER NOT NULL DEFAULT 0 CHECK(step >= 0),
			data BLOB,
			PRIMARY KEY(session_id, seq)
		)`,
		`CREATE TABLE IF NOT EXISTS action_journal (
			session_id TEXT NOT NULL,
			initial_checkpoint_id TEXT NOT NULL,
			action_key TEXT NOT NULL,
			result BLOB,
			has_result INTEGER NOT NULL DEFAULT 0 CHECK(has_result IN (0, 1)),
			PRIMARY KEY(session_id, initial_checkpoint_id, action_key),
			FOREIGN KEY(session_id, initial_checkpoint_id) REFERENCES checkpoints(session_id, checkpoint_id)
		)`,
		`CREATE TABLE IF NOT EXISTS session_plans (
			session_id TEXT PRIMARY KEY REFERENCES sessions(session_id),
			workflow_version TEXT NOT NULL,
			steps BLOB,
			plan_response TEXT NOT NULL DEFAULT '',
			plan_context TEXT NOT NULL DEFAULT ''
		)`,
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return databaseError("create session schema", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA user_version = 2`); err != nil {
		return databaseError("set session schema version", err)
	}
	if err := tx.Commit(); err != nil {
		return databaseError("commit session schema migration", err)
	}
	return nil
}

func canonicalDatabasePath(path string) (string, error) {
	if strings.TrimSpace(path) == "" || path == ":memory:" {
		return "", invalid("database path must name a durable file")
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve database path: %w", err)
	}
	if filepath.Base(absPath) == string(filepath.Separator) || filepath.Base(absPath) == "." {
		return "", invalid("database path must name a file")
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o700); err != nil {
		return "", fmt.Errorf("create database directory: %w", err)
	}
	file, err := os.OpenFile(absPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", fmt.Errorf("create database file: %w", err)
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("close database file: %w", err)
	}
	canonical, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return "", fmt.Errorf("canonicalize database path: %w", err)
	}
	return filepath.Clean(canonical), nil
}

func readSession(ctx context.Context, db *sql.DB, id string) (Session, error) {
	var result Session
	err := db.QueryRowContext(ctx, `SELECT session_id, revision, checkpoint_id, workflow_version, status, work_dir
		FROM sessions WHERE session_id = ?`, id).Scan(
		&result.ID, &result.Revision, &result.CheckpointID, &result.WorkflowVersion, &result.Status, &result.WorkDir)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, fmt.Errorf("session %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return Session{}, databaseError("read session", err)
	}
	if result.Status == "failed" {
		var raw []byte
		if err := db.QueryRowContext(ctx, `SELECT data FROM events WHERE session_id=? AND event_type='invalid_plan' ORDER BY seq DESC LIMIT 1`, id).Scan(&raw); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Session{}, databaseError("read session diagnostic", err)
		}
		if len(raw) > 0 {
			var diagnostic struct {
				Message string `json:"message"`
			}
			if err := json.Unmarshal(raw, &diagnostic); err != nil {
				return Session{}, fmt.Errorf("decode session diagnostic: %w", err)
			}
			result.Diagnostic = diagnostic.Message
		}
	}
	return result, nil
}

func readSessionTx(ctx context.Context, tx *sql.Tx, id string) (Session, error) {
	var result Session
	err := tx.QueryRowContext(ctx, `SELECT session_id, revision, checkpoint_id, workflow_version, status, work_dir
		FROM sessions WHERE session_id = ?`, id).Scan(
		&result.ID, &result.Revision, &result.CheckpointID, &result.WorkflowVersion, &result.Status, &result.WorkDir)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, fmt.Errorf("session %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return Session{}, databaseError("read session", err)
	}
	return result, nil
}

func appendEventsTx(ctx context.Context, tx *sql.Tx, session Session, events []Event) error {
	var seq int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events WHERE session_id = ?`, session.ID).Scan(&seq); err != nil {
		return databaseError("allocate event sequence", err)
	}
	for _, event := range events {
		if strings.TrimSpace(event.Type) == "" || event.Step < 0 {
			return invalid("event type must be nonempty and step must be nonnegative")
		}
		if event.Data != nil && !json.Valid(event.Data) {
			return invalid("event data must be valid JSON")
		}
		var nodeID any
		if event.NodeID != "" {
			nodeID = event.NodeID
		}
		var data any
		if event.Data != nil {
			data = []byte(event.Data)
		}
		seq++
		if _, err := tx.ExecContext(ctx, `INSERT INTO events
			(session_id, seq, workflow_version, event_type, node_id, step, data)
			VALUES(?, ?, ?, ?, ?, ?, ?)`,
			session.ID, seq, session.WorkflowVersion, event.Type, nodeID, event.Step, data); err != nil {
			return databaseError("append session event", err)
		}
	}
	return nil
}

func updateRevisionTx(ctx context.Context, tx *sql.Tx, id string, expected int64, extraCondition string) (Session, error) {
	result, err := tx.ExecContext(ctx, `UPDATE sessions SET revision = revision + 1
		WHERE session_id = ? AND revision = ? AND `+extraCondition, id, expected)
	if err != nil {
		return Session{}, databaseError("advance session revision", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return Session{}, databaseError("check session revision update", err)
	}
	if rows != 1 {
		return Session{}, ErrConflict
	}
	return readSessionTx(ctx, tx, id)
}

func (s *Store) checkpoint(ctx context.Context, sessionID, checkpointID string) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT graph FROM checkpoints WHERE session_id = ? AND checkpoint_id = ?`, sessionID, checkpointID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, databaseError("read checkpoint", err)
	}
	return bytes.Clone(data), nil
}

func randomID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func validID(id string) bool {
	return strings.TrimSpace(id) != ""
}

func checkContext(ctx context.Context) error {
	if ctx == nil {
		return invalid("context is nil")
	}
	return nil
}

func invalid(message string) error {
	return fmt.Errorf("%s: %w", message, ErrInvalid)
}

func databaseError(operation string, err error) error {
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) && (sqliteErr.Code()&0xff == 5 || sqliteErr.Code()&0xff == 6) {
		return fmt.Errorf("%s: %w", operation, ErrConflict)
	}
	return fmt.Errorf("%s: %w", operation, err)
}
