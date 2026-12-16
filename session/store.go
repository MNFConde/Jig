package session

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	sqlite "modernc.org/sqlite"
)

var (
	ErrInvalid            = errors.New("invalid request")
	ErrNotFound           = errors.New("not found")
	ErrConflict           = errors.New("revision or ownership conflict")
	ErrPending            = errors.New("external action result is pending confirmation")
	ErrContextUnavailable = errors.New("checkpoint message provenance is unavailable or ambiguous")
)

// Session is the public, durable session state. WorkDir is intentionally omitted
// from JSON because it is local execution context rather than a result field.
type Session struct {
	ID              string         `json:"session_id"`
	Revision        int64          `json:"revision"`
	CheckpointID    string         `json:"checkpoint_id"`
	WorkflowVersion string         `json:"workflow_version"`
	Status          string         `json:"status"`
	Diagnostic      string         `json:"diagnostic,omitempty"`
	WorkDir         string         `json:"-"`
	Clarification   *Clarification `json:"clarification,omitempty"`
}

// SessionSummary is the searchable metadata shown by local and remote session browsers.
type SessionSummary struct {
	ID              string     `json:"session_id"`
	Revision        int64      `json:"revision"`
	Status          string     `json:"status"`
	WorkDir         string     `json:"work_dir"`
	WorkflowVersion string     `json:"workflow_version"`
	UpdatedAt       *time.Time `json:"updated_at"`
	CheckpointID    string     `json:"-"`
}

// SessionPage contains one stable page of session summaries.
type SessionPage struct {
	Items      []SessionSummary `json:"items"`
	NextCursor string           `json:"next_cursor"`
}

// Failure describes the latest durable failure or unresolved action.
type Failure struct {
	Session  Session  `json:"-"`
	Revision int64    `json:"revision"`
	Status   string   `json:"status"`
	Events   []Event  `json:"events"`
	Actions  []Action `json:"actions,omitempty"`
	Recovery []string `json:"recovery,omitempty"`
}

// Action is a durable external action whose result may require recovery.
type Action struct {
	Key       string          `json:"key"`
	HasResult bool            `json:"has_result"`
	Result    json.RawMessage `json:"result,omitempty"`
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
	hosted   bool
}

// lockSessionID acquires the per-session OS lock used by all cross-process
// mutations. History operations should use the same helper for fencing.
func (s *Store) lockSessionID(id string) (*sessionFile, error) {
	hash := sha256.Sum256([]byte(id))
	return lockSession(filepath.Join(s.locksDir, hex.EncodeToString(hash[:])+".lock"))
}

// Open opens or initializes a version-1 session database. SQLite's immediate
// transactions serialize migration setup across independent processes.
func Open(ctx context.Context, path string) (*Store, error) {
	if ctx == nil {
		return nil, invalid("context is nil")
	}
	return openDatabase(ctx, path, "")
}

func openDatabase(ctx context.Context, path, binding string) (*Store, error) {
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

	// A Windows drive path needs the third slash in file:///C:/...; otherwise
	// the drive is parsed as a URI authority instead of an absolute file path.
	sqlitePath := filepath.ToSlash(canonicalPath)
	if !strings.HasPrefix(sqlitePath, "/") {
		sqlitePath = "/" + sqlitePath
	}
	dbURL := url.URL{Scheme: "file", Path: sqlitePath}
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
	store := &Store{db: db, locksDir: locksDir, hosted: binding != ""}
	if err := pingDatabase(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping SQLite session store: %w", err)
	}
	if err := store.migrate(ctx, binding); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// pingDatabase retries only transient SQLite lock contention during connection
// setup. The driver applies journal_mode=WAL as the connection is opened, so
// concurrent Open calls may briefly contend before Ping can run its SELECT.
func pingDatabase(ctx context.Context, db *sql.DB) error {
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := db.PingContext(ctx)
		if err == nil || !isSQLiteBusy(err) {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(25*time.Millisecond, remaining)):
			if !time.Now().Before(deadline) {
				return err
			}
		}
	}
}

func isSQLiteBusy(err error) bool {
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	code := sqliteErr.Code() & 0xff
	return code == 5 || code == 6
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

// ActiveSnapshot reads the active published definition.
func (s *Store) ActiveSnapshot(ctx context.Context) ([]byte, error) {
	var definition []byte
	err := s.db.QueryRowContext(ctx, `SELECT definition FROM workflow_snapshots JOIN store_state ON workflow_snapshots.version = store_state.active_version WHERE singleton = 1`).Scan(&definition)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("no active workflow: %w", ErrNotFound)
	}
	if err != nil {
		return nil, databaseError("read active workflow", err)
	}
	return bytes.Clone(definition), nil
}

// CreateWithDefault initializes an absent active workflow and binds a model-specific
// snapshot only when the active version is the built-in version, in one transaction.
func (s *Store) CreateWithDefault(ctx context.Context, workDir, defaultVersion string, definition []byte, boundVersion string, bound []byte) (Session, error) {
	return s.create(ctx, workDir, defaultVersion, definition, boundVersion, bound)
}

// Create atomically binds a new session to the currently active workflow and
// creates its explicit revision-zero checkpoint with no Eino graph bytes.
func (s *Store) Create(ctx context.Context, workDir string) (Session, error) {
	return s.create(ctx, workDir, "", nil, "", nil)
}

func (s *Store) create(ctx context.Context, workDir, defaultVersion string, definition []byte, boundVersion string, bound []byte) (Session, error) {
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
	if (!active.Valid || active.String == "") && defaultVersion != "" {
		if err := insertSnapshotTx(ctx, tx, defaultVersion, definition); err != nil {
			return Session{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE store_state SET active_version = ? WHERE singleton = 1`, defaultVersion); err != nil {
			return Session{}, databaseError("initialize workflow", err)
		}
		active.String, active.Valid = defaultVersion, true
	}
	if !active.Valid || active.String == "" {
		return Session{}, fmt.Errorf("no workflow version is active: %w", ErrInvalid)
	}
	if active.String == defaultVersion && boundVersion != defaultVersion {
		if err := insertSnapshotTx(ctx, tx, boundVersion, bound); err != nil {
			return Session{}, err
		}
		active.String = boundVersion
	}
	return createSessionTx(ctx, tx, workDir, active.String)
}

// CreateVersion pins an existing snapshot without switching the active version.
func (s *Store) CreateVersion(ctx context.Context, workDir, version string) (Session, error) {
	if strings.TrimSpace(workDir) == "" || version == "" {
		return Session{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, databaseError("begin versioned session", err)
	}
	defer tx.Rollback()
	var found int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM workflow_snapshots WHERE version=?", version).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, databaseError("check workflow version", err)
	}
	return createSessionTx(ctx, tx, workDir, version)
}

func createSessionTx(ctx context.Context, tx *sql.Tx, workDir, version string) (Session, error) {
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
		WorkflowVersion: version,
		Status:          "ready",
		WorkDir:         workDir,
	}
	updatedAt := timestampNow()
	if _, err := tx.ExecContext(ctx, `INSERT INTO sessions
		(session_id, revision, checkpoint_id, workflow_version, status, work_dir, owner_token, updated_at)
		VALUES(?, 0, ?, ?, 'ready', ?, '', ?)`, id, checkpointID, version, workDir, updatedAt); err != nil {
		return Session{}, databaseError("insert session", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoints(session_id, checkpoint_id, revision, graph, messages, status)
		VALUES(?, ?, 0, NULL, '[]', 'ready')`, id, checkpointID); err != nil {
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

func insertSnapshotTx(ctx context.Context, tx *sql.Tx, version string, definition []byte) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_snapshots(version, definition) VALUES(?, ?) ON CONFLICT(version) DO NOTHING`, version, definition); err != nil {
		return databaseError("store workflow snapshot", err)
	}
	var stored []byte
	if err := tx.QueryRowContext(ctx, `SELECT definition FROM workflow_snapshots WHERE version = ?`, version).Scan(&stored); err != nil {
		return databaseError("read workflow snapshot", err)
	}
	if !bytes.Equal(stored, definition) {
		return fmt.Errorf("workflow version %q already has a different definition: %w", version, ErrConflict)
	}
	return nil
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

// RecentSessions returns at most 20 sessions in reverse creation order.
func (s *Store) RecentSessions(ctx context.Context) ([]Session, error) {
	page, err := s.ListSessions(ctx, 20, "")
	if err != nil {
		return nil, err
	}
	result := make([]Session, 0, len(page.Items))
	for _, item := range page.Items {
		result = append(result, Session{
			ID: item.ID, Revision: item.Revision, CheckpointID: item.CheckpointID,
			WorkflowVersion: item.WorkflowVersion, Status: item.Status, WorkDir: item.WorkDir,
		})
	}
	return result, nil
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
	lock, err := s.lockSessionID(id)
	if err != nil {
		return Session{}, err
	}
	defer lock.Close()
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
	if current.Clarification != nil {
		return Session{}, ErrClarificationRequired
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
			event.Data = json.RawMessage(safeDiagnosticData(event.Type, bytes.Clone(data)))
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, databaseError("iterate session events", err)
	}
	return events, nil
}

// ReadEventBatch reads the session state and its events from one SQLite read transaction.
func (s *Store) ReadEventBatch(ctx context.Context, id string, after int64) (Session, []Event, int64, error) {
	return s.readEventBatch(ctx, id, after, 0)
}

// Failure returns the latest failure-related events and action journal entries
// associated with the current checkpoint. It is read-only across processes.
func (s *Store) Failure(ctx context.Context, id string) (Failure, error) {
	if err := checkContext(ctx); err != nil {
		return Failure{}, err
	}
	if s == nil || s.db == nil || !validID(id) {
		return Failure{}, invalid("store and valid session ID are required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Failure{}, databaseError("begin failure query", err)
	}
	defer tx.Rollback()
	state, err := readSessionTx(ctx, tx, id)
	if err != nil {
		return Failure{}, err
	}
	var recoverySeq int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM events WHERE session_id=? AND event_type='failure_recovery_requested'`, id).Scan(&recoverySeq); err != nil {
		return Failure{}, databaseError("read recovery boundary", err)
	}
	filtered := make([]Event, 0, 1)
	if state.Status == "failed" || state.Status == "pending_confirmation" {
		query := `SELECT seq,session_id,workflow_version,event_type,node_id,step,data FROM events WHERE session_id=? AND seq>? AND event_type IN ('failure_diagnostic','model_failed','specialist_failed','invalid_plan') ORDER BY seq DESC LIMIT 1`
		var latest Event
		var node sql.NullString
		var data []byte
		err := tx.QueryRowContext(ctx, query, id, recoverySeq).Scan(&latest.Seq, &latest.SessionID, &latest.WorkflowVersion, &latest.Type, &node, &latest.Step, &data)
		if errors.Is(err, sql.ErrNoRows) && state.Status == "pending_confirmation" {
			err = tx.QueryRowContext(ctx, `SELECT seq,session_id,workflow_version,event_type,node_id,step,data FROM events WHERE session_id=? AND seq>? AND node_id IS NOT NULL ORDER BY seq DESC LIMIT 1`, id, recoverySeq).Scan(&latest.Seq, &latest.SessionID, &latest.WorkflowVersion, &latest.Type, &node, &latest.Step, &data)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Failure{}, databaseError("read latest failure event", err)
		}
		if err == nil {
			if node.Valid {
				latest.NodeID = node.String
			}
			if data != nil {
				latest.Data = safeDiagnosticData(latest.Type, bytes.Clone(data))
			}
			filtered = append(filtered, latest)
		}
	}
	result := Failure{Session: state, Revision: state.Revision, Status: state.Status, Events: filtered}
	rows, err := tx.QueryContext(ctx, `SELECT action_key, result, has_result FROM action_journal WHERE session_id=? AND initial_checkpoint_id=? ORDER BY action_key`, id, state.CheckpointID)
	if err != nil {
		return Failure{}, databaseError("query failure actions", err)
	}
	defer rows.Close()
	for rows.Next() {
		var item Action
		var raw []byte
		var has int
		if err := rows.Scan(&item.Key, &raw, &has); err != nil {
			return Failure{}, databaseError("read failure action", err)
		}
		item.HasResult = has != 0
		if item.HasResult && json.Valid(raw) {
			item.Result = bytes.Clone(raw)
		}
		result.Actions = append(result.Actions, item)
		if state.Status == "pending_confirmation" && !item.HasResult {
			result.Recovery = []string{"confirm", "retry"}
		}
	}
	if err := rows.Err(); err != nil {
		return Failure{}, databaseError("iterate failure actions", err)
	}
	if err := rows.Close(); err != nil {
		return Failure{}, databaseError("close failure actions", err)
	}
	if state.Status == "failed" && len(filtered) > 0 {
		var detail struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(filtered[0].Data, &detail)
		if retryableFailure(detail.Code) {
			result.Recovery = []string{"retry"}
		}
	}
	if err := tx.Commit(); err != nil {
		return Failure{}, databaseError("commit failure query", err)
	}
	return result, nil
}

func (s *Store) migrate(ctx context.Context, binding string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return databaseError("begin session schema migration", err)
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return databaseError("read session schema version", err)
	}
	if binding != "" && version != 0 {
		if version != hostSchema {
			return ErrConflict
		}
		var existing string
		if err := tx.QueryRowContext(ctx, "SELECT binding FROM host_identity").Scan(&existing); err != nil || existing != binding {
			return ErrConflict
		}
		return tx.Commit()
	}
	if version > 7 {
		return fmt.Errorf("session database schema version %d is newer than supported version 7", version)
	}
	if version == 7 {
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
			owner_token TEXT NOT NULL DEFAULT '',
			updated_at INTEGER
		)`,
		`CREATE TABLE IF NOT EXISTS checkpoints (
			session_id TEXT NOT NULL REFERENCES sessions(session_id),
			checkpoint_id TEXT NOT NULL,
			revision INTEGER NOT NULL CHECK(revision >= 0),
			graph BLOB,
			event_seq INTEGER NOT NULL DEFAULT 0,
			messages BLOB NOT NULL DEFAULT '[]',
			context BLOB NOT NULL DEFAULT '[]',
			status TEXT NOT NULL DEFAULT 'ready',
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
		`CREATE INDEX IF NOT EXISTS clarification_event_idx ON events(session_id, seq)
			WHERE event_type IN ('clarification_requested','clarification_resolved','session_rewound')`,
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
		`CREATE TABLE IF NOT EXISTS checkpoint_plans (
			session_id TEXT NOT NULL,
			checkpoint_id TEXT NOT NULL,
			workflow_version TEXT NOT NULL,
			steps BLOB,
			plan_response TEXT NOT NULL DEFAULT '',
			plan_context TEXT NOT NULL DEFAULT '',
			PRIMARY KEY(session_id,checkpoint_id),
			FOREIGN KEY(session_id,checkpoint_id) REFERENCES checkpoints(session_id,checkpoint_id)
		)`,
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return databaseError("create session schema", err)
		}
	}
	if version < 6 {
		rows, err := tx.QueryContext(ctx, `PRAGMA table_info(checkpoints)`)
		if err != nil {
			return databaseError("inspect checkpoint context schema", err)
		}
		found := false
		for rows.Next() {
			var cid, notnull, pk int
			var name, typ string
			var def sql.NullString
			if err := rows.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
				rows.Close()
				return databaseError("read checkpoint context schema", err)
			}
			if name == "context" {
				found = true
			}
		}
		if err := rows.Close(); err != nil {
			return databaseError("close checkpoint context schema", err)
		}
		if !found {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE checkpoints ADD COLUMN context BLOB NOT NULL DEFAULT '[]'`); err != nil {
				return databaseError("migrate checkpoint context", err)
			}
		}
	}
	if version < 3 {
		rows, err := tx.QueryContext(ctx, `PRAGMA table_info(action_journal)`)
		if err != nil {
			return databaseError("inspect action recovery schema", err)
		}
		found := false
		for rows.Next() {
			var cid, notnull, pk int
			var name, typ string
			var def sql.NullString
			if err := rows.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
				rows.Close()
				return databaseError("inspect action recovery schema", err)
			}
			if name == "retry_authorized" {
				found = true
			}
		}
		if err := rows.Close(); err != nil {
			return databaseError("close action recovery schema", err)
		}
		if !found {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE action_journal ADD COLUMN retry_authorized INTEGER NOT NULL DEFAULT 0 CHECK(retry_authorized IN (0, 1))`); err != nil {
				return databaseError("migrate action recovery state", err)
			}
		}
	}
	if version < 4 {
		columns := []struct{ name, ddl string }{{"event_seq", `ALTER TABLE checkpoints ADD COLUMN event_seq INTEGER NOT NULL DEFAULT 0`}, {"messages", `ALTER TABLE checkpoints ADD COLUMN messages BLOB NOT NULL DEFAULT '[]'`}, {"status", `ALTER TABLE checkpoints ADD COLUMN status TEXT NOT NULL DEFAULT 'ready'`}}
		for _, column := range columns {
			rows, err := tx.QueryContext(ctx, `PRAGMA table_info(checkpoints)`)
			if err != nil {
				return databaseError("inspect checkpoint history schema", err)
			}
			found := false
			for rows.Next() {
				var cid, notnull, pk int
				var name, typ string
				var def sql.NullString
				if err := rows.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
					rows.Close()
					return databaseError("inspect checkpoint history schema", err)
				}
				if name == column.name {
					found = true
				}
			}
			if err := rows.Close(); err != nil {
				return databaseError("close checkpoint history schema", err)
			}
			if !found {
				if _, err := tx.ExecContext(ctx, column.ddl); err != nil {
					return databaseError("migrate checkpoint history schema", err)
				}
			}
		}
		if version > 0 {
			if err := backfillCheckpointHistory(ctx, tx); err != nil {
				return err
			}
		}
	}
	if version < 5 && version > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO checkpoint_plans(session_id,checkpoint_id,workflow_version,steps,plan_response,plan_context)
			SELECT p.session_id,s.checkpoint_id,p.workflow_version,p.steps,p.plan_response,p.plan_context FROM session_plans p JOIN sessions s ON s.session_id=p.session_id`); err != nil {
			return databaseError("migrate session plans to checkpoint history", err)
		}
	}
	if version < 7 {
		rows, err := tx.QueryContext(ctx, `PRAGMA table_info(sessions)`)
		if err != nil {
			return databaseError("inspect session summary schema", err)
		}
		found := false
		for rows.Next() {
			var cid, notnull, pk int
			var name, typ string
			var def sql.NullString
			if err := rows.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
				rows.Close()
				return databaseError("read session summary schema", err)
			}
			if name == "updated_at" {
				found = true
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return databaseError("iterate session summary schema", err)
		}
		if err := rows.Close(); err != nil {
			return databaseError("close session summary schema", err)
		}
		if !found {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE sessions ADD COLUMN updated_at INTEGER`); err != nil {
				return databaseError("migrate session update timestamp", err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA user_version = 7`); err != nil {
		return databaseError("set session schema version", err)
	}
	if binding != "" {
		if _, err := tx.ExecContext(ctx, "CREATE TABLE host_identity(binding TEXT PRIMARY KEY)"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO host_identity VALUES(?)", binding); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", hostSchema)); err != nil {
			return err
		}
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
	canonical, err := canonicalDatabaseAlias(filepath.Clean(absPath))
	if err != nil {
		return "", fmt.Errorf("canonicalize database path: %w", err)
	}
	return filepath.Clean(canonical), nil
}

func readSession(ctx context.Context, db *sql.DB, id string) (Session, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Session{}, databaseError("begin session status query", err)
	}
	defer tx.Rollback()
	var result Session
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT s.session_id, s.revision, s.checkpoint_id, s.workflow_version, s.status, s.work_dir,
		CASE WHEN s.status IN ('failed', 'pending_confirmation') THEN (
			SELECT e.data FROM events e
			WHERE e.session_id = s.session_id AND e.event_type IN ('invalid_plan', 'failure_diagnostic')
			  AND e.seq > COALESCE((SELECT MAX(r.seq) FROM events r
			    WHERE r.session_id = s.session_id AND r.event_type = 'failure_recovery_requested'), 0)
			ORDER BY e.seq DESC LIMIT 1
		) END FROM sessions s WHERE s.session_id = ?`, id).Scan(
		&result.ID, &result.Revision, &result.CheckpointID, &result.WorkflowVersion, &result.Status, &result.WorkDir, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, fmt.Errorf("session %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return Session{}, databaseError("read session", err)
	}
	if len(raw) > 0 {
		raw = safeDiagnosticData("failure_diagnostic", raw)
		var diagnostic struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(raw, &diagnostic); err != nil {
			return Session{}, fmt.Errorf("decode session diagnostic: %w", err)
		}
		result.Diagnostic = diagnostic.Message
	}
	result.Clarification, err = readClarification(ctx, tx, id)
	return result, err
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
	result.Clarification, err = readClarification(ctx, tx, id)
	return result, err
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
	result, err := tx.ExecContext(ctx, `UPDATE sessions SET revision = revision + 1, updated_at = ?
		WHERE session_id = ? AND revision = ? AND `+extraCondition, timestampNow(), id, expected)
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
	if isSQLiteBusy(err) {
		return fmt.Errorf("%s: %w", operation, ErrConflict)
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func backfillCheckpointHistory(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT session_id,checkpoint_id FROM checkpoints WHERE revision>0 ORDER BY session_id,revision`)
	if err != nil {
		return databaseError("read legacy checkpoints", err)
	}
	type row struct{ session, id string }
	items := []row{}
	for rows.Next() {
		var v row
		if err := rows.Scan(&v.session, &v.id); err != nil {
			rows.Close()
			return databaseError("read legacy checkpoint", err)
		}
		items = append(items, v)
	}
	if err := rows.Close(); err != nil {
		return databaseError("close legacy checkpoints", err)
	}
	seen := map[string]int{}
	for _, item := range items {
		offset := seen[item.session]
		seen[item.session]++
		var seq int64
		var boundaryType string
		err := tx.QueryRowContext(ctx, `SELECT seq,event_type FROM events WHERE session_id=? AND event_type IN ('step_paused','workflow_completed') ORDER BY seq LIMIT 1 OFFSET ?`, item.session, offset).Scan(&seq, &boundaryType)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return databaseError("find legacy checkpoint boundary", err)
		}
		if errors.Is(err, sql.ErrNoRows) {
			seq = 0
			boundaryType = "step_paused"
		}
		status := "paused"
		if boundaryType == "workflow_completed" {
			status = "completed"
		}
		messageRows, err := tx.QueryContext(ctx, `SELECT data FROM events WHERE session_id=? AND event_type='message' AND seq<=? ORDER BY seq`, item.session, seq)
		if err != nil {
			return databaseError("read legacy checkpoint messages", err)
		}
		messages := []string{}
		for messageRows.Next() {
			var raw []byte
			var m struct {
				Text string `json:"text"`
			}
			if err := messageRows.Scan(&raw); err != nil {
				messageRows.Close()
				return databaseError("read legacy message", err)
			}
			if err := json.Unmarshal(raw, &m); err != nil {
				messageRows.Close()
				return fmt.Errorf("decode legacy message: %w", err)
			}
			messages = append(messages, m.Text)
		}
		if err := messageRows.Close(); err != nil {
			return databaseError("close legacy messages", err)
		}
		encoded, _ := json.Marshal(messages)
		if _, err := tx.ExecContext(ctx, `UPDATE checkpoints SET event_seq=?,messages=?,status=? WHERE session_id=? AND checkpoint_id=?`, seq, encoded, status, item.session, item.id); err != nil {
			return databaseError("backfill legacy checkpoint", err)
		}
	}
	return nil
}
