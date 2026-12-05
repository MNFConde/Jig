package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDatabasePathSelection(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_DATA_HOME", root)
	t.Setenv("JIG_DB", "environment.db")
	got, err := databasePath("explicit.db", true)
	if err != nil || !strings.HasSuffix(got, string(filepath.Separator)+"explicit.db") {
		t.Fatalf("explicit: %q %v", got, err)
	}
	got, err = databasePath("", false)
	if err != nil || !strings.HasSuffix(got, string(filepath.Separator)+"environment.db") {
		t.Fatalf("environment: %q %v", got, err)
	}
	if _, err := databasePath("", true); err == nil {
		t.Fatal("empty explicit path accepted")
	}
	t.Setenv("JIG_DB", "")
	if _, err := databasePath("", false); err == nil {
		t.Fatal("empty environment path accepted")
	}
	if err := os.Unsetenv("JIG_DB"); err != nil {
		t.Fatal(err)
	}
	got, err = databasePath("", false)
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(filepath.Dir(exe), "state.db") {
		t.Fatalf("default: %q", got)
	}
	legacy := filepath.Join(root, "jig", "state.db")
	if err := os.MkdirAll(filepath.Dir(legacy), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("legacy"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := databasePath("", false); err == nil || !strings.Contains(err.Error(), legacy) {
		t.Fatalf("legacy detection: %v", err)
	}
	if _, err := databasePath(legacy, true); err != nil {
		t.Fatalf("explicit legacy: %v", err)
	}
}

func TestDefaultDatabaseConflicts(t *testing.T) {
	root := t.TempDir()
	newer := filepath.Join(root, "new.db")
	older := filepath.Join(root, "old.db")
	if err := os.WriteFile(older, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := chooseDefaultDatabase(newer, older); err == nil {
		t.Fatal("old-only database not detected")
	}
	if err := os.WriteFile(newer, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := chooseDefaultDatabase(newer, older); err == nil {
		t.Fatal("both databases not detected")
	}
	if err := os.Remove(newer); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(older, newer); err != nil {
		t.Skip(err)
	}
	if _, err := chooseDefaultDatabase(newer, older); err != nil {
		t.Fatalf("same database rejected: %v", err)
	}
}

func TestDatabaseOpenErrorIncludesPathAndRemedy(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "file")
	if err := os.WriteFile(parent, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "db")
	opts := options{database: path, databaseSet: true}
	_, err := opts.open(t.Context())
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "--db") {
		t.Fatalf("error=%v", err)
	}
}

func TestReadOnlyDatabaseDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows ACLs are checked by native acceptance")
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0700) })
	path := filepath.Join(root, "state.db")
	opts := options{database: path, databaseSet: true}
	svc, err := opts.open(t.Context())
	if err == nil {
		_ = svc.Close()
		t.Skip("process can write to a read-only directory")
	}
	if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "JIG_DB") {
		t.Fatalf("error=%v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected database: %v", err)
	}
}
