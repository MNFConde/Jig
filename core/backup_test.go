package core

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"jig/session"
)

func TestBackupLegacySessionAndWAL(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	source := filepath.Join(root, "old.db")
	dest := filepath.Join(root, "new.db")
	work := filepath.Join(root, "work")
	data, err := os.ReadFile("../testdata/phase2-paused-schema3.db")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(work, "checks.log"), []byte("verified\n"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	id := "d8af599fb6b654598f51a9d19fd7637e"
	if _, err = db.ExecContext(ctx, "UPDATE sessions SET work_dir=? WHERE session_id=?", work, id); err != nil {
		t.Fatal(err)
	}
	if err = session.BackupDatabase(ctx, source, dest); err != nil {
		t.Fatal(err)
	}
	if err = session.BackupDatabase(ctx, source, dest); err == nil {
		t.Fatal("overwrote destination")
	}
	svc, err := Open(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	state, err := svc.Status(ctx, id)
	if err != nil || state.Status != "paused" || state.Revision != 2 || state.WorkDir != work || state.WorkflowVersion == "" {
		t.Fatalf("state=%+v err=%v", state, err)
	}
	result, err := svc.Advance(ctx, id, state.Revision)
	if err != nil || result.Status != "completed" || result.WorkflowVersion != state.WorkflowVersion {
		t.Fatalf("resume=%+v err=%v", result, err)
	}
	log, err := os.ReadFile(filepath.Join(work, "checks.log"))
	if err != nil || string(log) != "verified\nverified\n" {
		t.Fatalf("remaining step did not run once: %q %v", log, err)
	}
}
