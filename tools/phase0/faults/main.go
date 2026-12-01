package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

const (
	probeTimeout = 15 * time.Second
	busyTimeout  = 10_000
)

var ErrConflict = errors.New("revision or ownership conflict")

type ChildResult struct {
	Outcome    string `json:"outcome"`
	Token      string `json:"token,omitempty"`
	Fence      int64  `json:"fence,omitempty"`
	Launched   bool   `json:"launched,omitempty"`
	Result     string `json:"result,omitempty"`
	Revision   int64  `json:"revision,omitempty"`
	Checkpoint int64  `json:"checkpoint,omitempty"`
}

type Report struct {
	Runtime            string                `json:"runtime"`
	SQLiteDriver       string                `json:"sqlite_driver"`
	DatabaseLocation   string                `json:"database_location"`
	ConcurrentClaim    ConcurrentClaimReport `json:"concurrent_claim"`
	CrashBeforeResult  CrashReport           `json:"crash_before_result"`
	CrashAfterResult   CrashReport           `json:"crash_after_result"`
	RecoveryAssumption string                `json:"recovery_assumption"`
}

type ConcurrentClaimReport struct {
	ExpectedRevision       int64  `json:"expected_revision"`
	Claimed                int    `json:"claimed"`
	Conflicts              int    `json:"conflicts"`
	ExternalActionCalls    int    `json:"external_action_calls"`
	ConflictWorkerLaunched bool   `json:"conflict_worker_launched"`
	WinnerToken            string `json:"winner_token"`
}

type CrashReport struct {
	KilledBy               string `json:"killed_by"`
	ActionID               string `json:"action_id"`
	ExternalActionCalls    int    `json:"external_action_calls"`
	ResultPersistedAtCrash bool   `json:"result_persisted_at_crash"`
	RecoveryOutcome        string `json:"recovery_outcome"`
	CheckpointBefore       int64  `json:"checkpoint_before"`
	CheckpointAfter        int64  `json:"checkpoint_after"`
	RevisionBefore         int64  `json:"revision_before"`
	RevisionAfter          int64  `json:"revision_after"`
	ResultReuseCount       int64  `json:"result_reuse_count"`
	StaleOwnerCommit       string `json:"stale_owner_commit,omitempty"`
}

type actionRecord struct {
	status     string
	result     sql.NullString
	reuseCount int64
}

type childProcess struct {
	cmd    *exec.Cmd
	output bytes.Buffer
	done   chan struct{}
	err    error
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "child" {
		if err := runChild(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if err := runProbe(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runProbe() (runErr error) {
	workDir, err := os.MkdirTemp("/tmp", "jig-phase0-faults-")
	if err != nil {
		return fmt.Errorf("create native temporary directory: %w", err)
	}
	keepArtifacts := true
	defer func() {
		if keepArtifacts {
			fmt.Fprintf(os.Stderr, "probe artifacts retained at %s\n", workDir)
			return
		}
		if err := os.RemoveAll(workDir); err != nil && runErr == nil {
			runErr = fmt.Errorf("remove probe artifacts: %w", err)
		}
	}()

	dbPath := filepath.Join(workDir, "probe.sqlite")
	effectLog := filepath.Join(workDir, "external-actions.log")
	db, err := openDB(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := initializeDB(db); err != nil {
		return err
	}
	for _, session := range []struct {
		id         string
		revision   int64
		checkpoint int64
	}{
		{id: "race", revision: 7, checkpoint: 2},
		{id: "crash-before", revision: 11, checkpoint: 4},
		{id: "crash-after", revision: 21, checkpoint: 9},
	} {
		if err := insertSession(db, session.id, session.revision, session.checkpoint); err != nil {
			return err
		}
	}

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find probe executable: %w", err)
	}

	race, err := runConcurrentClaim(db, exe, workDir, effectLog)
	if err != nil {
		return err
	}
	before, err := runCrashCase(db, exe, workDir, effectLog, crashCase{
		sessionID: "crash-before", actionID: "action-before-result", revision: 11, checkpoint: 4,
		crashMode: "crash-before-result", oldToken: "owner-before-old",
	})
	if err != nil {
		return err
	}
	after, err := runCrashCase(db, exe, workDir, effectLog, crashCase{
		sessionID: "crash-after", actionID: "action-after-result", revision: 21, checkpoint: 9,
		crashMode: "crash-after-result", oldToken: "owner-after-old",
		checkStaleOwner: true,
	})
	if err != nil {
		return err
	}

	report := Report{
		Runtime:            runtime.Version(),
		SQLiteDriver:       "modernc.org/sqlite v1.54.0",
		DatabaseLocation:   "/tmp (native tmpfs; no SQLite files on the FUSE workspace mount)",
		ConcurrentClaim:    race,
		CrashBeforeResult:  before,
		CrashAfterResult:   after,
		RecoveryAssumption: "The parent observes SIGKILL completion through Wait before clearing the old owner. Production cannot infer process death from elapsed time alone; recovery needs authoritative liveness plus fencing, or an explicit external reconciliation/idempotency contract.",
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		return fmt.Errorf("write probe report: %w", err)
	}
	keepArtifacts = false
	return nil
}

func runChild(args []string) error {
	if len(args) == 0 {
		return errors.New("missing child mode")
	}
	switch args[0] {
	case "compete":
		return childCompete(args[1:])
	case "crash-before-result", "crash-after-result":
		return childCrash(args[0], args[1:])
	case "recover":
		return childRecover(args[1:])
	default:
		return fmt.Errorf("unknown child mode %q", args[0])
	}
}

func childCompete(args []string) error {
	if len(args) != 7 {
		return errors.New("compete requires db, session, revision, token, ready path, release path, and effect log")
	}
	dbPath, sessionID := args[0], args[1]
	revision, err := parseInt(args[2])
	if err != nil {
		return err
	}
	token, readyPath, releasePath, effectLog := args[3], args[4], args[5], args[6]
	db, err := openDB(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := initializeDB(db); err != nil {
		return err
	}
	if err := writeSyncedFile(readyPath, []byte("ready")); err != nil {
		return err
	}
	if err := waitForFile(releasePath, probeTimeout); err != nil {
		return fmt.Errorf("waiting for concurrent release: %w", err)
	}
	fence, err := claimSession(db, sessionID, revision, token)
	if errors.Is(err, ErrConflict) {
		return writeJSON(ChildResult{Outcome: "conflict", Token: token, Launched: false})
	}
	if err != nil {
		return err
	}
	if err := appendExternalEffect(effectLog, "race-action", token); err != nil {
		return err
	}
	return writeJSON(ChildResult{Outcome: "claimed", Token: token, Fence: fence, Launched: true})
}

func childCrash(mode string, args []string) error {
	if len(args) != 7 {
		return fmt.Errorf("%s requires db, session, revision, token, action ID, effect log, and ready path", mode)
	}
	dbPath, sessionID := args[0], args[1]
	revision, err := parseInt(args[2])
	if err != nil {
		return err
	}
	token, actionID, effectLog, readyPath := args[3], args[4], args[5], args[6]
	db, err := openDB(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := initializeDB(db); err != nil {
		return err
	}
	fence, err := claimSession(db, sessionID, revision, token)
	if err != nil {
		return fmt.Errorf("claim before external action: %w", err)
	}
	if err := recordIntent(db, sessionID, actionID, token, fence); err != nil {
		return err
	}
	if err := appendExternalEffect(effectLog, actionID, token); err != nil {
		return err
	}
	result := "effect-result:" + actionID
	if mode == "crash-after-result" {
		if err := persistActionResult(db, sessionID, actionID, token, fence, result); err != nil {
			return err
		}
	}
	if err := pauseAtBoundary(readyPath); err != nil {
		return err
	}
	if mode == "crash-before-result" {
		if err := persistActionResult(db, sessionID, actionID, token, fence, result); err != nil {
			return err
		}
	}
	return errors.New("crash boundary was released without termination")
}

func childRecover(args []string) error {
	if len(args) != 5 && len(args) != 7 {
		return errors.New("recover requires db, session, revision, token, action ID, and optional ready/release paths")
	}
	dbPath, sessionID := args[0], args[1]
	revision, err := parseInt(args[2])
	if err != nil {
		return err
	}
	token, actionID := args[3], args[4]
	db, err := openDB(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	fence, err := claimSession(db, sessionID, revision, token)
	if err != nil {
		return fmt.Errorf("claim for recovery: %w", err)
	}
	if len(args) == 7 {
		if err := writeSyncedFile(args[5], []byte("recovery claim held")); err != nil {
			return err
		}
		if err := waitForFile(args[6], probeTimeout); err != nil {
			return fmt.Errorf("waiting to continue recovery: %w", err)
		}
	}
	action, err := readAction(db, sessionID, actionID)
	if err != nil {
		return err
	}
	if !action.result.Valid {
		if err := markWaitingConfirmation(db, sessionID, actionID, revision, token, fence); err != nil {
			return err
		}
		return writeJSON(ChildResult{Outcome: "pending_confirmation", Token: token, Fence: fence})
	}
	if err := advanceKnownResult(db, sessionID, actionID, revision, token, fence); err != nil {
		return err
	}
	currentRevision, checkpoint, err := readSessionPosition(db, sessionID)
	if err != nil {
		return err
	}
	return writeJSON(ChildResult{
		Outcome: "reused_result", Token: token, Fence: fence, Result: action.result.String,
		Revision: currentRevision, Checkpoint: checkpoint,
	})
}

func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open SQLite database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect to SQLite database: %w", err)
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout = %d", busyTimeout)); err != nil {
		db.Close()
		return nil, fmt.Errorf("configure SQLite busy timeout: %w", err)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		db.Close()
		return nil, fmt.Errorf("enable SQLite foreign keys: %w", err)
	}
	return db, nil
}

func initializeDB(db *sql.DB) error {
	if _, err := db.Exec("PRAGMA journal_mode = WAL"); err != nil {
		return fmt.Errorf("set SQLite WAL mode: %w", err)
	}
	const schema = `
CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	revision INTEGER NOT NULL,
	checkpoint INTEGER NOT NULL,
	owner_token TEXT NOT NULL DEFAULT '',
	fence INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'active',
	last_result TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS actions (
	session_id TEXT NOT NULL REFERENCES sessions(id),
	action_id TEXT NOT NULL,
	status TEXT NOT NULL,
	result TEXT,
	reuse_count INTEGER NOT NULL DEFAULT 0,
	owner_token TEXT NOT NULL,
	fence INTEGER NOT NULL,
	PRIMARY KEY (session_id, action_id)
);`
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("create probe schema: %w", err)
	}
	return nil
}

func insertSession(db *sql.DB, id string, revision, checkpoint int64) error {
	if _, err := db.Exec("INSERT INTO sessions (id, revision, checkpoint) VALUES (?, ?, ?)", id, revision, checkpoint); err != nil {
		return fmt.Errorf("insert session %s: %w", id, err)
	}
	return nil
}

func claimSession(db *sql.DB, sessionID string, revision int64, token string) (int64, error) {
	result, err := db.Exec(`UPDATE sessions
SET owner_token = ?, fence = fence + 1
WHERE id = ? AND revision = ? AND owner_token = '' AND status = 'active'`, token, sessionID, revision)
	if err != nil {
		return 0, fmt.Errorf("claim session %s: %w", sessionID, err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read claim result for %s: %w", sessionID, err)
	}
	if changed != 1 {
		return 0, ErrConflict
	}
	var fence int64
	if err := db.QueryRow("SELECT fence FROM sessions WHERE id = ? AND owner_token = ?", sessionID, token).Scan(&fence); err != nil {
		return 0, fmt.Errorf("read claimed fence for %s: %w", sessionID, err)
	}
	return fence, nil
}

func recordIntent(db *sql.DB, sessionID, actionID, token string, fence int64) error {
	_, err := db.Exec(`INSERT INTO actions (session_id, action_id, status, owner_token, fence)
VALUES (?, ?, 'intent', ?, ?)`, sessionID, actionID, token, fence)
	if err != nil {
		return fmt.Errorf("persist action intent %s: %w", actionID, err)
	}
	return nil
}

func persistActionResult(db *sql.DB, sessionID, actionID, token string, fence int64, result string) error {
	res, err := db.Exec(`UPDATE actions
SET status = 'result_recorded', result = ?
WHERE session_id = ? AND action_id = ? AND status = 'intent' AND result IS NULL
	AND owner_token = ? AND fence = ?`, result, sessionID, actionID, token, fence)
	if err != nil {
		return fmt.Errorf("persist action result %s: %w", actionID, err)
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("read result persistence for %s: %w", actionID, err)
	}
	if changed != 1 {
		return fmt.Errorf("persist action result %s: %w", actionID, ErrConflict)
	}
	return nil
}

func markWaitingConfirmation(db *sql.DB, sessionID, actionID string, revision int64, token string, fence int64) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin waiting-confirmation transaction: %w", err)
	}
	defer tx.Rollback()
	actionRes, err := tx.Exec(`UPDATE actions SET status = 'waiting_confirmation'
WHERE session_id = ? AND action_id = ? AND result IS NULL AND status IN ('intent', 'waiting_confirmation')`, sessionID, actionID)
	if err != nil {
		return fmt.Errorf("mark action waiting for confirmation: %w", err)
	}
	changed, err := actionRes.RowsAffected()
	if err != nil || changed != 1 {
		if err != nil {
			return fmt.Errorf("read waiting-confirmation action update: %w", err)
		}
		return fmt.Errorf("mark action waiting for confirmation: %w", ErrConflict)
	}
	sessionRes, err := tx.Exec(`UPDATE sessions SET status = 'waiting_confirmation', owner_token = ''
WHERE id = ? AND revision = ? AND owner_token = ? AND fence = ?`, sessionID, revision, token, fence)
	if err != nil {
		return fmt.Errorf("release session for confirmation: %w", err)
	}
	changed, err = sessionRes.RowsAffected()
	if err != nil || changed != 1 {
		if err != nil {
			return fmt.Errorf("read confirmation session update: %w", err)
		}
		return fmt.Errorf("release session for confirmation: %w", ErrConflict)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit waiting-confirmation state: %w", err)
	}
	return nil
}

func advanceKnownResult(db *sql.DB, sessionID, actionID string, revision int64, token string, fence int64) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin known-result recovery: %w", err)
	}
	defer tx.Rollback()
	var result sql.NullString
	var reuseCount int64
	if err := tx.QueryRow(`SELECT result, reuse_count FROM actions WHERE session_id = ? AND action_id = ?`, sessionID, actionID).Scan(&result, &reuseCount); err != nil {
		return fmt.Errorf("load action result %s: %w", actionID, err)
	}
	if !result.Valid {
		return errors.New("known-result recovery called without a persisted result")
	}
	if reuseCount != 0 {
		return fmt.Errorf("action result %s already consumed: %w", actionID, ErrConflict)
	}
	actionRes, err := tx.Exec(`UPDATE actions SET status = 'consumed', reuse_count = reuse_count + 1
WHERE session_id = ? AND action_id = ? AND result IS NOT NULL AND reuse_count = 0`, sessionID, actionID)
	if err != nil {
		return fmt.Errorf("mark known result reused: %w", err)
	}
	changed, err := actionRes.RowsAffected()
	if err != nil || changed != 1 {
		if err != nil {
			return fmt.Errorf("read known-result update: %w", err)
		}
		return fmt.Errorf("mark known result reused: %w", ErrConflict)
	}
	sessionRes, err := tx.Exec(`UPDATE sessions
SET revision = revision + 1, checkpoint = checkpoint + 1, status = 'active', owner_token = '', last_result = ?
WHERE id = ? AND revision = ? AND owner_token = ? AND fence = ? AND status = 'active'`, result.String, sessionID, revision, token, fence)
	if err != nil {
		return fmt.Errorf("advance recovered checkpoint: %w", err)
	}
	changed, err = sessionRes.RowsAffected()
	if err != nil || changed != 1 {
		if err != nil {
			return fmt.Errorf("read recovered checkpoint update: %w", err)
		}
		return fmt.Errorf("advance recovered checkpoint: %w", ErrConflict)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit recovered checkpoint: %w", err)
	}
	return nil
}

func clearOwnershipAfterDeath(db *sql.DB, sessionID, token string, fence, revision int64) error {
	// The harness calls this only after Wait has confirmed the owner process is dead.
	res, err := db.Exec(`UPDATE sessions SET owner_token = ''
WHERE id = ? AND revision = ? AND owner_token = ? AND fence = ? AND status = 'active'`, sessionID, revision, token, fence)
	if err != nil {
		return fmt.Errorf("clear dead owner for %s: %w", sessionID, err)
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("read owner-clear result for %s: %w", sessionID, err)
	}
	if changed != 1 {
		return fmt.Errorf("clear dead owner for %s: %w", sessionID, ErrConflict)
	}
	return nil
}

func readAction(db *sql.DB, sessionID, actionID string) (actionRecord, error) {
	var action actionRecord
	err := db.QueryRow(`SELECT status, result, reuse_count FROM actions WHERE session_id = ? AND action_id = ?`, sessionID, actionID).
		Scan(&action.status, &action.result, &action.reuseCount)
	if err != nil {
		return actionRecord{}, fmt.Errorf("read action %s: %w", actionID, err)
	}
	return action, nil
}

func readSessionPosition(db *sql.DB, sessionID string) (int64, int64, error) {
	var revision, checkpoint int64
	if err := db.QueryRow("SELECT revision, checkpoint FROM sessions WHERE id = ?", sessionID).Scan(&revision, &checkpoint); err != nil {
		return 0, 0, fmt.Errorf("read session position %s: %w", sessionID, err)
	}
	return revision, checkpoint, nil
}

func readSessionState(db *sql.DB, sessionID string) (revision, checkpoint, fence int64, owner, status, lastResult string, err error) {
	err = db.QueryRow(`SELECT revision, checkpoint, fence, owner_token, status, last_result FROM sessions WHERE id = ?`, sessionID).
		Scan(&revision, &checkpoint, &fence, &owner, &status, &lastResult)
	if err != nil {
		err = fmt.Errorf("read session state %s: %w", sessionID, err)
	}
	return
}

func runConcurrentClaim(db *sql.DB, exe, workDir, effectLog string) (ConcurrentClaimReport, error) {
	const revision int64 = 7
	readyA := filepath.Join(workDir, "race-a.ready")
	readyB := filepath.Join(workDir, "race-b.ready")
	release := filepath.Join(workDir, "race.release")
	childA, err := startChild(exe, "compete", dbPathFromLog(effectLog), "race", strconv.FormatInt(revision, 10), "owner-a", readyA, release, effectLog)
	if err != nil {
		return ConcurrentClaimReport{}, err
	}
	childB, err := startChild(exe, "compete", dbPathFromLog(effectLog), "race", strconv.FormatInt(revision, 10), "owner-b", readyB, release, effectLog)
	if err != nil {
		_ = childA.cmd.Process.Kill()
		_ = childA.wait(probeTimeout)
		return ConcurrentClaimReport{}, err
	}
	if err := waitForChildrenReady([]*childProcess{childA, childB}, []string{readyA, readyB}, probeTimeout); err != nil {
		killAndWait(childA)
		killAndWait(childB)
		return ConcurrentClaimReport{}, err
	}
	if err := writeSyncedFile(release, []byte("go")); err != nil {
		killAndWait(childA)
		killAndWait(childB)
		return ConcurrentClaimReport{}, err
	}
	if err := childA.wait(probeTimeout); err != nil {
		return ConcurrentClaimReport{}, childFailure("race owner-a", childA, err)
	}
	if err := childB.wait(probeTimeout); err != nil {
		return ConcurrentClaimReport{}, childFailure("race owner-b", childB, err)
	}
	resultA, err := decodeChildResult(childA.output.String())
	if err != nil {
		return ConcurrentClaimReport{}, fmt.Errorf("decode race owner-a output: %w", err)
	}
	resultB, err := decodeChildResult(childB.output.String())
	if err != nil {
		return ConcurrentClaimReport{}, fmt.Errorf("decode race owner-b output: %w", err)
	}
	results := []ChildResult{resultA, resultB}
	claimed, conflicts, launches := 0, 0, 0
	winner := ""
	conflictLaunched := false
	for _, result := range results {
		switch result.Outcome {
		case "claimed":
			claimed++
			winner = result.Token
			if result.Launched {
				launches++
			}
		case "conflict":
			conflicts++
			conflictLaunched = result.Launched
			if result.Launched {
				launches++
			}
		default:
			return ConcurrentClaimReport{}, fmt.Errorf("unexpected race outcome %q", result.Outcome)
		}
	}
	actionCalls, err := countExternalEffects(effectLog, "race-action")
	if err != nil {
		return ConcurrentClaimReport{}, err
	}
	revisionNow, _, _, owner, _, _, err := readSessionState(db, "race")
	if err != nil {
		return ConcurrentClaimReport{}, err
	}
	if claimed != 1 || conflicts != 1 || launches != 1 || actionCalls != 1 || conflictLaunched || owner != winner || revisionNow != revision {
		return ConcurrentClaimReport{}, fmt.Errorf("concurrent claim invariant failed: claimed=%d conflicts=%d launches=%d external calls=%d conflict launched=%v owner=%q revision=%d", claimed, conflicts, launches, actionCalls, conflictLaunched, owner, revisionNow)
	}
	return ConcurrentClaimReport{
		ExpectedRevision: revision, Claimed: claimed, Conflicts: conflicts, ExternalActionCalls: actionCalls,
		ConflictWorkerLaunched: conflictLaunched, WinnerToken: winner,
	}, nil
}

// dbPathFromLog uses the probe's colocated temp directory for the SQLite file.
func dbPathFromLog(effectLog string) string {
	return filepath.Join(filepath.Dir(effectLog), "probe.sqlite")
}

type crashCase struct {
	sessionID       string
	actionID        string
	revision        int64
	checkpoint      int64
	crashMode       string
	oldToken        string
	checkStaleOwner bool
}

func runCrashCase(db *sql.DB, exe, workDir, effectLog string, tc crashCase) (CrashReport, error) {
	ready := filepath.Join(workDir, tc.sessionID+".crash.ready")
	crashChild, err := startChild(exe, tc.crashMode, dbPathFromLog(effectLog), tc.sessionID,
		strconv.FormatInt(tc.revision, 10), tc.oldToken, tc.actionID, effectLog, ready)
	if err != nil {
		return CrashReport{}, err
	}
	if err := waitForChildrenReady([]*childProcess{crashChild}, []string{ready}, probeTimeout); err != nil {
		killAndWait(crashChild)
		return CrashReport{}, err
	}
	if err := assertCrashBoundary(db, effectLog, tc); err != nil {
		killAndWait(crashChild)
		return CrashReport{}, err
	}
	if err := crashChild.cmd.Process.Kill(); err != nil {
		killAndWait(crashChild)
		return CrashReport{}, fmt.Errorf("kill %s owner process: %w", tc.sessionID, err)
	}
	if err := crashChild.wait(probeTimeout); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != -1 {
			return CrashReport{}, fmt.Errorf("owner process did not terminate by signal: %w; output=%s", err, crashChild.output.String())
		}
	} else {
		return CrashReport{}, fmt.Errorf("owner process %s exited normally instead of being killed", tc.sessionID)
	}
	if !wasKilledBySIGKILL(crashChild.cmd.ProcessState) {
		return CrashReport{}, fmt.Errorf("owner process %s was not terminated by SIGKILL", tc.sessionID)
	}

	_, _, oldFence, owner, _, _, err := readSessionState(db, tc.sessionID)
	if err != nil {
		return CrashReport{}, err
	}
	if owner != tc.oldToken {
		return CrashReport{}, fmt.Errorf("expected dead owner %q for %s, got %q", tc.oldToken, tc.sessionID, owner)
	}
	if err := clearOwnershipAfterDeath(db, tc.sessionID, tc.oldToken, oldFence, tc.revision); err != nil {
		return CrashReport{}, err
	}

	recoveryToken := "owner-" + tc.sessionID + "-recovery"
	var recovery ChildResult
	staleOutcome := ""
	if tc.checkStaleOwner {
		recoveryReady := filepath.Join(workDir, tc.sessionID+".recovery.ready")
		continueRecovery := filepath.Join(workDir, tc.sessionID+".recovery.continue")
		recoverChild, err := startChild(exe, "recover", dbPathFromLog(effectLog), tc.sessionID,
			strconv.FormatInt(tc.revision, 10), recoveryToken, tc.actionID, recoveryReady, continueRecovery)
		if err != nil {
			return CrashReport{}, err
		}
		if err := waitForChildrenReady([]*childProcess{recoverChild}, []string{recoveryReady}, probeTimeout); err != nil {
			killAndWait(recoverChild)
			return CrashReport{}, err
		}
		staleErr := advanceKnownResult(db, tc.sessionID, tc.actionID, tc.revision, tc.oldToken, oldFence)
		if !errors.Is(staleErr, ErrConflict) {
			killAndWait(recoverChild)
			return CrashReport{}, fmt.Errorf("stale owner was not fenced: got error %v", staleErr)
		}
		staleOutcome = "conflict"
		if err := writeSyncedFile(continueRecovery, []byte("continue")); err != nil {
			killAndWait(recoverChild)
			return CrashReport{}, err
		}
		if err := recoverChild.wait(probeTimeout); err != nil {
			return CrashReport{}, childFailure("known-result recovery", recoverChild, err)
		}
		recovery, err = decodeChildResult(recoverChild.output.String())
		if err != nil {
			return CrashReport{}, fmt.Errorf("decode recovery output: %w", err)
		}
	} else {
		recoverChild, err := startChild(exe, "recover", dbPathFromLog(effectLog), tc.sessionID,
			strconv.FormatInt(tc.revision, 10), recoveryToken, tc.actionID)
		if err != nil {
			return CrashReport{}, err
		}
		if err := recoverChild.wait(probeTimeout); err != nil {
			return CrashReport{}, childFailure("unknown-result recovery", recoverChild, err)
		}
		recovery, err = decodeChildResult(recoverChild.output.String())
		if err != nil {
			return CrashReport{}, fmt.Errorf("decode recovery output: %w", err)
		}
	}

	action, err := readAction(db, tc.sessionID, tc.actionID)
	if err != nil {
		return CrashReport{}, err
	}
	revisionAfter, checkpointAfter, _, ownerAfter, sessionStatus, lastResult, err := readSessionState(db, tc.sessionID)
	if err != nil {
		return CrashReport{}, err
	}
	callCount, err := countExternalEffects(effectLog, tc.actionID)
	if err != nil {
		return CrashReport{}, err
	}
	resultPersisted := tc.crashMode == "crash-after-result"
	if tc.crashMode == "crash-before-result" {
		if recovery.Outcome != "pending_confirmation" || action.result.Valid || action.reuseCount != 0 || action.status != "waiting_confirmation" ||
			callCount != 1 || revisionAfter != tc.revision || checkpointAfter != tc.checkpoint || sessionStatus != "waiting_confirmation" || ownerAfter != "" {
			return CrashReport{}, fmt.Errorf("unknown-result recovery invariant failed: outcome=%q action=%+v calls=%d revision=%d checkpoint=%d status=%q owner=%q", recovery.Outcome, action, callCount, revisionAfter, checkpointAfter, sessionStatus, ownerAfter)
		}
	} else {
		if recovery.Outcome != "reused_result" || !action.result.Valid || action.result.String != "effect-result:"+tc.actionID || action.reuseCount != 1 || action.status != "consumed" ||
			callCount != 1 || revisionAfter != tc.revision+1 || checkpointAfter != tc.checkpoint+1 || sessionStatus != "active" || ownerAfter != "" || lastResult != action.result.String {
			return CrashReport{}, fmt.Errorf("known-result recovery invariant failed: outcome=%q action=%+v calls=%d revision=%d checkpoint=%d status=%q owner=%q lastResult=%q", recovery.Outcome, action, callCount, revisionAfter, checkpointAfter, sessionStatus, ownerAfter, lastResult)
		}
	}
	return CrashReport{
		KilledBy: "SIGKILL", ActionID: tc.actionID, ExternalActionCalls: callCount,
		ResultPersistedAtCrash: resultPersisted, RecoveryOutcome: recovery.Outcome,
		CheckpointBefore: tc.checkpoint, CheckpointAfter: checkpointAfter,
		RevisionBefore: tc.revision, RevisionAfter: revisionAfter,
		ResultReuseCount: action.reuseCount, StaleOwnerCommit: staleOutcome,
	}, nil
}

func assertCrashBoundary(db *sql.DB, effectLog string, tc crashCase) error {
	revision, checkpoint, _, owner, _, _, err := readSessionState(db, tc.sessionID)
	if err != nil {
		return err
	}
	if revision != tc.revision || checkpoint != tc.checkpoint || owner != tc.oldToken {
		return fmt.Errorf("unexpected pre-kill session state for %s: revision=%d checkpoint=%d owner=%q", tc.sessionID, revision, checkpoint, owner)
	}
	action, err := readAction(db, tc.sessionID, tc.actionID)
	if err != nil {
		return err
	}
	calls, err := countExternalEffects(effectLog, tc.actionID)
	if err != nil {
		return err
	}
	if calls != 1 {
		return fmt.Errorf("expected one external effect before killing %s, got %d", tc.sessionID, calls)
	}
	if tc.crashMode == "crash-before-result" && (action.result.Valid || action.status != "intent") {
		return fmt.Errorf("pre-result boundary already has a result: %+v", action)
	}
	if tc.crashMode == "crash-after-result" && (!action.result.Valid || action.result.String != "effect-result:"+tc.actionID || action.status != "result_recorded") {
		return fmt.Errorf("post-result boundary has no persisted result: %+v", action)
	}
	return nil
}

func startChild(exe string, args ...string) (*childProcess, error) {
	commandArgs := append([]string{"child"}, args...)
	cmd := exec.Command(exe, commandArgs...)
	child := &childProcess{cmd: cmd, done: make(chan struct{})}
	cmd.Stdout = &child.output
	cmd.Stderr = &child.output
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start child %v: %w", args, err)
	}
	go func() {
		child.err = cmd.Wait()
		close(child.done)
	}()
	return child, nil
}

func (child *childProcess) wait(timeout time.Duration) error {
	select {
	case <-child.done:
		return child.err
	case <-time.After(timeout):
		return fmt.Errorf("child wait timed out after %s", timeout)
	}
}

func childFailure(name string, child *childProcess, err error) error {
	if err == nil {
		return fmt.Errorf("%s exited without error; output=%s", name, strings.TrimSpace(child.output.String()))
	}
	return fmt.Errorf("%s failed: %w; output=%s", name, err, strings.TrimSpace(child.output.String()))
}

func waitForChildrenReady(children []*childProcess, paths []string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		ready := true
		for _, path := range paths {
			if _, err := os.Stat(path); err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("check child ready marker %s: %w", path, err)
				}
				ready = false
			}
		}
		if ready {
			return nil
		}
		for _, child := range children {
			select {
			case <-child.done:
				return childFailure("child exited before ready", child, child.err)
			default:
			}
		}
		if time.Now().After(deadline) {
			var diagnostics []string
			for _, child := range children {
				killAndWait(child)
				diagnostics = append(diagnostics, fmt.Sprintf("pid=%d wait=%v output=%q", child.cmd.Process.Pid, child.err, strings.TrimSpace(child.output.String())))
			}
			return fmt.Errorf("timed out waiting for child ready markers %v; child diagnostics: %s", paths, strings.Join(diagnostics, "; "))
		}
		<-ticker.C
	}
}

func waitForFile(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("check %s: %w", path, err)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func pauseAtBoundary(readyPath string) error {
	if err := writeSyncedFile(readyPath, []byte("boundary reached")); err != nil {
		return fmt.Errorf("write crash boundary marker: %w", err)
	}
	for {
		time.Sleep(time.Hour)
	}
}

func writeSyncedFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create marker %s: %w", path, err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return fmt.Errorf("write marker %s: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("sync marker %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close marker %s: %w", path, err)
	}
	return nil
}

func appendExternalEffect(path, actionID, token string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open external effect log: %w", err)
	}
	line := fmt.Sprintf("%s|%d|%s\n", actionID, os.Getpid(), token)
	if _, err := file.WriteString(line); err != nil {
		file.Close()
		return fmt.Errorf("append external effect %s: %w", actionID, err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("sync external effect %s: %w", actionID, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close external effect log: %w", err)
	}
	return nil
}

func countExternalEffects(path, actionID string) (int, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read external effect log: %w", err)
	}
	count := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		if strings.SplitN(line, "|", 2)[0] == actionID {
			count++
		}
	}
	return count, nil
}

func wasKilledBySIGKILL(state *os.ProcessState) bool {
	if state == nil {
		return false
	}
	waitStatus, ok := state.Sys().(syscall.WaitStatus)
	return ok && waitStatus.Signaled() && waitStatus.Signal() == syscall.SIGKILL
}

func killAndWait(child *childProcess) {
	if child == nil || child.cmd.Process == nil {
		return
	}
	_ = child.cmd.Process.Kill()
	_ = child.wait(probeTimeout)
}

func parseInt(value string) (int64, error) {
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse integer %q: %w", value, err)
	}
	return parsed, nil
}

func writeJSON(value ChildResult) error {
	if err := json.NewEncoder(os.Stdout).Encode(value); err != nil {
		return fmt.Errorf("write child result: %w", err)
	}
	return nil
}

func decodeChildResult(output string) (ChildResult, error) {
	var result ChildResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(output)), &result); err != nil {
		return ChildResult{}, fmt.Errorf("decode %q: %w", strings.TrimSpace(output), err)
	}
	return result, nil
}
