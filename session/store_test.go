package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func testStore(t *testing.T) (*Store, Session) {
	t.Helper()
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Publish(ctx, "workflow-v1", []byte(`{"schema_version":1}`)); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	session, err := store.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return store, session
}

func TestCreateBindsPublishedSnapshotAndInitialCheckpoint(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.Create(ctx, t.TempDir()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Create without an active version: got %v, want ErrInvalid", err)
	}
	definition := []byte(`{"schema_version":1,"start":"plan"}`)
	if err := store.Publish(ctx, "v1", definition); err != nil {
		t.Fatal(err)
	}
	if err := store.Publish(ctx, "v1", definition); err != nil {
		t.Fatalf("republishing the same snapshot: %v", err)
	}
	if err := store.Publish(ctx, "v1", []byte(`{"different":true}`)); !errors.Is(err, ErrConflict) {
		t.Fatalf("mutating an immutable version: got %v, want ErrConflict", err)
	}
	session, err := store.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if session.ID == "" || session.CheckpointID == "" || session.Revision != 0 || session.Status != "ready" || session.WorkflowVersion != "v1" {
		t.Fatalf("unexpected initial session: %+v", session)
	}
	snapshot, err := store.ReadSnapshot(ctx, session.WorkflowVersion)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(snapshot, definition) {
		t.Fatalf("snapshot = %s, want %s", snapshot, definition)
	}
	checkpoint, err := store.checkpoint(ctx, session.ID, session.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint != nil {
		t.Fatalf("initial graph checkpoint = %q, want nil", checkpoint)
	}
	events, err := store.Events(ctx, session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Seq != 1 || events[0].Type != "session_created" {
		t.Fatalf("initial events = %+v, want one session_created event", events)
	}
}

func TestDatabasePathWithURLCharactersPersists(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state #1 %.db")
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Publish(ctx, "v1", []byte("snapshot")); err != nil {
		t.Fatal(err)
	}
	state, err := store.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if got, err := reopened.Status(ctx, state.ID); err != nil || got.WorkflowVersion != "v1" {
		t.Fatalf("reopen database %q: state=%+v error=%v", path, got, err)
	}
}

func TestVersionOneDatabaseMigratesToPlanTable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `DROP TABLE session_plans; PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var version int
	if err := store.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 7 {
		t.Fatalf("database schema version = %d, want 7", version)
	}
	var count int
	if err := store.db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='session_plans'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("session_plans table was not created during v1 migration")
	}
}

func TestExplicitRetryAuthorizesOnlyNextResumeAndFencesRevision(t *testing.T) {
	ctx := context.Background()
	store, before := testStore(t)
	attempt, err := store.Claim(ctx, before.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, launch, err := attempt.Action(ctx, "command:step-1"); err != nil || !launch {
		t.Fatalf("initial action: launch=%v err=%v", launch, err)
	}
	if _, err := attempt.Commit(ctx, "pending_confirmation", nil, []Event{{Type: "pending_confirmation"}}); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.Retry(ctx, before.ID, 1, "command:step-1")
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Revision != 2 || recovered.Status != "ready" {
		t.Fatalf("retry recovery = %+v", recovered)
	}
	if _, err := store.Retry(ctx, before.ID, 1, "command:step-1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate recovery = %v, want conflict", err)
	}
	resume, err := store.Claim(ctx, before.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer resume.Close()
	if _, launch, err := resume.Action(ctx, "command:step-1"); err != nil || !launch {
		t.Fatalf("explicit retry launch=%v err=%v", launch, err)
	}
}

func TestExplicitConfirmationStoresValidatedResult(t *testing.T) {
	ctx := context.Background()
	store, before := testStore(t)
	attempt, err := store.Claim(ctx, before.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := attempt.Action(ctx, "command:step-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := attempt.Commit(ctx, "pending_confirmation", nil, []Event{{Type: "pending_confirmation"}}); err != nil {
		t.Fatal(err)
	}
	known := []byte(`{"exit_code":7,"stdout":"out","stderr":"err","stdout_truncated":false,"stderr_truncated":true}`)
	unknown := []byte(`{"exit_code":null,"stdout":"out","stderr":"err","stdout_truncated":false,"stderr_truncated":true}`)
	if _, err := store.Confirm(ctx, before.ID, 1, "command:step-1", unknown); !errors.Is(err, ErrInvalid) {
		t.Fatalf("confirmation with a null exit code = %v, want invalid request", err)
	}
	state, err := store.Confirm(ctx, before.ID, 1, "command:step-1", known)
	if err != nil {
		t.Fatal(err)
	}
	if state.Revision != 2 {
		t.Fatalf("confirmed revision = %d", state.Revision)
	}
	if _, err := store.Confirm(ctx, before.ID, 1, "command:step-1", known); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate confirmation = %v, want conflict", err)
	}
	resume, err := store.Claim(ctx, before.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer resume.Close()
	got, launch, err := resume.Action(ctx, "command:step-1")
	if err != nil || launch || !bytes.Equal(got, known) {
		t.Fatalf("confirmed action = %s launch=%v err=%v", got, launch, err)
	}
}

func TestAppendAdvancesRevisionAndPersistsOrderedEvent(t *testing.T) {
	ctx := context.Background()
	store, before := testStore(t)
	got, err := store.Append(ctx, before.ID, 0, "hello")
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 1 || got.CheckpointID != before.CheckpointID || got.Status != before.Status {
		t.Fatalf("appended session = %+v", got)
	}
	events, err := store.Events(ctx, before.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Seq != 2 || events[0].Type != "message" {
		t.Fatalf("events after cursor 1 = %+v", events)
	}
	var payload struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(events[0].Data, &payload); err != nil || payload.Text != "hello" {
		t.Fatalf("message payload = %s, err = %v", events[0].Data, err)
	}
	if _, err := store.Append(ctx, before.ID, 0, "stale"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale append: got %v, want ErrConflict", err)
	}
}

func TestUnknownSessionReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	store, _ := testStore(t)
	if _, err := store.Status(ctx, "missing-session"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Status for unknown session: got %v, want ErrNotFound", err)
	}
	if _, err := store.Claim(ctx, "../../not-a-lock-path", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Claim for unknown session: got %v, want ErrNotFound", err)
	}
}

func TestClaimFencesOwnersAndInterruptedHistory(t *testing.T) {
	ctx := context.Background()
	store, session := testStore(t)
	first, err := store.Claim(ctx, session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(ctx, session.ID, 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("second live claim: got %v, want ErrConflict", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(ctx, session.ID, 0, "must not rewrite interrupted attempt"); !errors.Is(err, ErrConflict) {
		t.Fatalf("append after interrupted attempt: got %v, want ErrConflict", err)
	}
	second, err := store.Claim(ctx, session.ID, 0)
	if err != nil {
		t.Fatalf("claim after OS lock release: %v", err)
	}
	defer second.Close()
	if _, _, err := first.Action(ctx, "plan:0"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale owner action: got %v, want ErrConflict", err)
	}
	if _, err := first.Commit(ctx, "paused", []byte("stale"), nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale owner commit: got %v, want ErrConflict", err)
	}
	if got, err := store.Status(ctx, session.ID); err != nil || got.Revision != 0 || got.CheckpointID != session.CheckpointID {
		t.Fatalf("status after stale owner calls = %+v, err = %v", got, err)
	}
}

func TestSessionLockUsesCanonicalDatabasePath(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	actualDir := filepath.Join(root, "actual")
	aliasDir := filepath.Join(root, "alias")
	if err := os.Mkdir(actualDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		output, err := exec.Command("cmd.exe", "/c", "mklink", "/J", aliasDir, actualDir).CombinedOutput()
		if err != nil {
			t.Fatalf("create directory junction: %v: %s", err, output)
		}
	} else if err := os.Symlink(actualDir, aliasDir); err != nil {
		t.Fatal(err)
	}
	first, err := Open(ctx, filepath.Join(actualDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Open(ctx, filepath.Join(aliasDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := first.Publish(ctx, "v1", []byte("snapshot")); err != nil {
		t.Fatal(err)
	}
	session, err := first.Create(ctx, actualDir)
	if err != nil {
		t.Fatal(err)
	}
	advance, err := first.Claim(ctx, session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer advance.Close()
	if _, err := second.Claim(ctx, session.ID, 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("claim through a symlink spelling: got %v, want ErrConflict", err)
	}
}

func TestSessionLockUsesCaseAliasWhenFilesystemSupportsIt(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	path := filepath.Join(root, "State.DB")
	first, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	alias := filepath.Join(root, "state.db")
	if _, err := os.Stat(alias); err != nil {
		t.Skip("filesystem is case-sensitive")
	}
	second, err := Open(ctx, alias)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := first.Publish(ctx, "v1", []byte("snapshot")); err != nil {
		t.Fatal(err)
	}
	session, err := first.Create(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	advance, err := first.Claim(ctx, session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer advance.Close()
	if _, err := second.Claim(ctx, session.ID, 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("claim through case alias: got %v, want ErrConflict", err)
	}
}

func TestOpenRejectsHardLinkedDatabaseAliases(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	databasePath := filepath.Join(root, "state.db")
	store, err := Open(ctx, databasePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(databasePath, filepath.Join(root, "alias.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, filepath.Join(root, "alias.db")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Open hard-linked alias: got %v, want ErrInvalid", err)
	}
}

func TestSessionLockReleasedAfterProcessCrash(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Publish(ctx, "v1", []byte("snapshot")); err != nil {
		t.Fatal(err)
	}
	session, err := store.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestSessionLockCrashChild$", "--")
	cmd.Env = append(os.Environ(), "JIG_LOCK_CHILD_DB="+path, "JIG_LOCK_CHILD_SESSION="+session.ID)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || line != "locked\n" {
		_ = cmd.Process.Kill()
		t.Fatalf("child lock handshake = %q, err=%v", line, err)
	}
	contender, err := Open(ctx, path)
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatal(err)
	}
	if _, err := contender.Claim(ctx, session.ID, 0); !errors.Is(err, ErrConflict) {
		_ = cmd.Process.Kill()
		t.Fatalf("claim while child alive: %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	claim, err := contender.Claim(ctx, session.ID, 0)
	if err != nil {
		t.Fatalf("claim after child crash: %v", err)
	}
	_ = claim.Close()
	_ = contender.Close()
}

func TestSessionLockCrashChild(t *testing.T) {
	path := os.Getenv("JIG_LOCK_CHILD_DB")
	id := os.Getenv("JIG_LOCK_CHILD_SESSION")
	if path == "" || id == "" {
		return
	}
	store, err := Open(context.Background(), path)
	if err != nil {
		os.Exit(2)
	}
	if _, err := store.Claim(context.Background(), id, 0); err != nil {
		os.Exit(3)
	}
	_, _ = os.Stdout.WriteString("locked\n")
	select {}
}

func TestConcurrentOpenInitializesSchemaOnce(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	const openers = 8
	start := make(chan struct{})
	errs := make(chan error, openers)
	stores := make(chan *Store, openers)
	var workers sync.WaitGroup
	workers.Add(openers)
	for range openers {
		go func() {
			defer workers.Done()
			<-start
			store, err := Open(ctx, path)
			if err != nil {
				errs <- err
				return
			}
			stores <- store
		}()
	}
	close(start)
	workers.Wait()
	close(errs)
	close(stores)
	for err := range errs {
		t.Errorf("concurrent Open: %v", err)
	}
	opened := 0
	for store := range stores {
		opened++
		if err := store.Close(); err != nil {
			t.Errorf("close concurrent store: %v", err)
		}
	}
	if opened != openers {
		t.Fatalf("opened %d stores, want %d", opened, openers)
	}
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Publish(ctx, "v1", []byte("after concurrent migration")); err != nil {
		t.Fatalf("schema not usable after concurrent migration: %v", err)
	}
}

func TestOpenPreservesVersionOneSessionAndSnapshot(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	definition := []byte(`{"schema_version":1,"start":"plan"}`)
	first, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Publish(ctx, "v1", definition); err != nil {
		t.Fatal(err)
	}
	created, err := first.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	got, err := second.Status(ctx, created.ID)
	if err != nil || got != created {
		t.Fatalf("reopened session = %+v, err = %v; want %+v", got, err, created)
	}
	snapshot, err := second.ReadSnapshot(ctx, "v1")
	if err != nil || !bytes.Equal(snapshot, definition) {
		t.Fatalf("reopened snapshot = %s, err = %v", snapshot, err)
	}
	newSession, err := second.Create(ctx, t.TempDir())
	if err != nil || newSession.WorkflowVersion != "v1" {
		t.Fatalf("reopened active version = %q, err = %v", newSession.WorkflowVersion, err)
	}
}

func TestCommitRollsBackCheckpointAndEventsTogether(t *testing.T) {
	ctx := context.Background()
	store, before := testStore(t)
	advance, err := store.Claim(ctx, before.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer advance.Close()
	badEvents := []Event{{Type: "node_done", Data: json.RawMessage(`{`)}}
	if _, err := advance.Commit(ctx, "paused", []byte("new graph checkpoint"), badEvents); !errors.Is(err, ErrInvalid) {
		t.Fatalf("commit with invalid event: got %v, want ErrInvalid", err)
	}
	unchanged, err := store.Status(ctx, before.ID)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Revision != before.Revision || unchanged.CheckpointID != before.CheckpointID || unchanged.Status != before.Status {
		t.Fatalf("failed commit partially changed session: before=%+v after=%+v", before, unchanged)
	}
	events, err := store.Events(ctx, before.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("failed commit persisted events: %+v", events)
	}
	if checkpoint, err := store.checkpoint(ctx, before.ID, before.CheckpointID); err != nil || checkpoint != nil {
		t.Fatalf("failed commit changed baseline checkpoint: %q, err=%v", checkpoint, err)
	}

	committed, err := advance.Commit(ctx, "paused", []byte("new graph checkpoint"), []Event{{Type: "step_paused", Data: json.RawMessage(`{"step":1}`)}})
	if err != nil {
		t.Fatal(err)
	}
	if committed.Revision != 1 || committed.CheckpointID == before.CheckpointID || committed.Status != "paused" {
		t.Fatalf("successful pause = %+v", committed)
	}
	checkpoint, err := store.checkpoint(ctx, committed.ID, committed.CheckpointID)
	if err != nil || !bytes.Equal(checkpoint, []byte("new graph checkpoint")) {
		t.Fatalf("new checkpoint = %q, err = %v", checkpoint, err)
	}
	events, err = store.Events(ctx, before.ID, 1)
	if err != nil || len(events) != 1 || events[0].Type != "step_paused" || events[0].Seq != 2 {
		t.Fatalf("successful commit event = %+v, err = %v", events, err)
	}

	next, err := store.Claim(ctx, committed.ID, committed.Revision)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	failed, err := next.Commit(ctx, "failed", []byte("must be discarded"), []Event{{Type: "step_failed"}})
	if err != nil {
		t.Fatal(err)
	}
	if failed.Revision != 2 || failed.CheckpointID != committed.CheckpointID || failed.Status != "failed" {
		t.Fatalf("failed attempt should preserve checkpoint: %+v", failed)
	}
	if _, err := store.Append(ctx, failed.ID, failed.Revision, "after failure"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("append to failed session: got %v, want ErrInvalid", err)
	}
	if _, err := store.Claim(ctx, failed.ID, failed.Revision); !errors.Is(err, ErrInvalid) {
		t.Fatalf("claim failed session: got %v, want ErrInvalid", err)
	}
}

func TestCompletedSessionMayUseNilTerminalCheckpoint(t *testing.T) {
	ctx := context.Background()
	store, before := testStore(t)
	advance, err := store.Claim(ctx, before.ID, before.Revision)
	if err != nil {
		t.Fatal(err)
	}
	completed, err := advance.Commit(ctx, "completed", nil, []Event{{Type: "workflow_completed"}})
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != "completed" || completed.Revision != 1 || completed.CheckpointID == before.CheckpointID {
		t.Fatalf("completed session = %+v", completed)
	}
	checkpoint, err := store.checkpoint(ctx, completed.ID, completed.CheckpointID)
	if err != nil || checkpoint != nil {
		t.Fatalf("terminal checkpoint = %q, err = %v", checkpoint, err)
	}
	if err := advance.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(ctx, completed.ID, completed.Revision, "after completion"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("append to completed session: got %v, want ErrInvalid", err)
	}
}

func TestCrashBeforeActionResultRequiresConfirmation(t *testing.T) {
	ctx := context.Background()
	store, before := testStore(t)
	first, err := store.Claim(ctx, before.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	result, launch, err := first.Action(ctx, "command:step-1")
	if err != nil || !launch || result != nil {
		t.Fatalf("first action = (%q, %v, %v), want (nil, true, nil)", result, launch, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := store.Claim(ctx, before.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	result, launch, err = second.Action(ctx, "command:step-1")
	if !errors.Is(err, ErrPending) || launch || result != nil {
		t.Fatalf("recovered unknown action = (%q, %v, %v), want (nil, false, ErrPending)", result, launch, err)
	}
	got, err := second.Commit(ctx, "pending_confirmation", []byte("must not advance"), []Event{{Type: "action_pending_confirmation"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 1 || got.CheckpointID != before.CheckpointID || got.Status != "pending_confirmation" {
		t.Fatalf("pending confirmation advanced checkpoint: %+v", got)
	}
	if _, err := store.Claim(ctx, got.ID, got.Revision); !errors.Is(err, ErrPending) {
		t.Fatalf("claim pending-confirmation session: got %v, want ErrPending", err)
	}
}

func TestCrashAfterActionResultReusesDurableResult(t *testing.T) {
	ctx := context.Background()
	store, before := testStore(t)
	first, err := store.Claim(ctx, before.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, launch, err := first.Action(ctx, "command:step-1"); err != nil || !launch {
		t.Fatalf("first action launch = %v, err = %v", launch, err)
	}
	known := []byte(`{"exit_code":0,"stdout":"ok"}`)
	if err := first.SaveAction(ctx, "command:step-1", known); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := store.Claim(ctx, before.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	gotResult, launch, err := second.Action(ctx, "command:step-1")
	if err != nil || launch || !bytes.Equal(gotResult, known) {
		t.Fatalf("recovered action = (%q, %v, %v), want persisted result and no launch", gotResult, launch, err)
	}
	got, err := second.Commit(ctx, "paused", []byte("resumed graph"), []Event{{Type: "command_result_reused"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 1 || got.CheckpointID == before.CheckpointID || got.Status != "paused" {
		t.Fatalf("resumed commit = %+v", got)
	}
	if err := first.SaveAction(ctx, "command:step-1", known); !errors.Is(err, ErrConflict) {
		t.Fatalf("old owner saved after takeover: got %v, want ErrConflict", err)
	}
}

func TestEmptyActionResultIsDifferentFromUnknownResult(t *testing.T) {
	ctx := context.Background()
	store, session := testStore(t)
	advance, err := store.Claim(ctx, session.ID, session.Revision)
	if err != nil {
		t.Fatal(err)
	}
	defer advance.Close()
	if _, launch, err := advance.Action(ctx, "command:no-output"); err != nil || !launch {
		t.Fatalf("initial action = launch %v, err %v", launch, err)
	}
	if err := advance.SaveAction(ctx, "command:no-output", []byte{}); err != nil {
		t.Fatal(err)
	}
	result, launch, err := advance.Action(ctx, "command:no-output")
	if err != nil || launch || result == nil || len(result) != 0 {
		t.Fatalf("empty known result = (%q, %v, %v), want non-nil empty result without launch", result, launch, err)
	}
	if err := advance.SaveAction(ctx, "command:no-output", []byte{}); err != nil {
		t.Fatalf("saving the same empty result again: %v", err)
	}
}

func TestBackupDatabaseFailureLeavesNoDestination(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "invalid.db")
	target := filepath.Join(root, "backup.db")
	if err := os.WriteFile(source, []byte("not a SQLite database"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := BackupDatabase(t.Context(), source, target); err == nil {
		t.Fatal("invalid database accepted")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("incomplete destination published: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("source removed: %v", err)
	}
}

func TestExplicitVersionKeepsActiveWorkflow(t *testing.T) {
	ctx := t.Context()
	store, old := testStore(t)
	if err := store.Publish(ctx, "new", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	for version, want := range map[string]error{"": ErrInvalid, "missing": ErrNotFound} {
		if _, err := store.CreateVersion(ctx, old.WorkDir, version); !errors.Is(err, want) {
			t.Fatalf("%q: %v", version, err)
		}
	}
	pinned, err := store.CreateVersion(ctx, old.WorkDir, old.WorkflowVersion)
	if err != nil || pinned.WorkflowVersion != old.WorkflowVersion {
		t.Fatal(pinned, err)
	}
	active, err := store.Create(ctx, old.WorkDir)
	if err != nil || active.WorkflowVersion != "new" {
		t.Fatal(active, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateVersion(ctx, old.WorkDir, "new"); err == nil {
		t.Fatal("closed database accepted a session")
	}
}
