package core

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jig/session"
)

func TestForkChecksDirectoryIdentity(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	source := filepath.Join(root, "SourceDirectory")
	if err := os.Mkdir(source, 0o700); err != nil {
		t.Fatal(err)
	}
	svc, err := Open(ctx, filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	definition, err := os.ReadFile("../examples/two-step.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishWorkflow(ctx, definition); err != nil {
		t.Fatal(err)
	}
	state, err := svc.Create(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	assertRejected := func(path string) {
		t.Helper()
		if _, err := svc.Fork(ctx, state.ID, state.Revision, state.CheckpointID, path); !errors.Is(err, session.ErrInvalid) {
			t.Fatalf("fork to %q: expected invalid request, got %v", path, err)
		}
	}
	assertRejected(source)
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(source, alias); err == nil {
		assertRejected(alias)
	} else {
		t.Logf("symlink unavailable: %v", err)
	}
	if runtime.GOOS == "windows" {
		junction := filepath.Join(root, "junction")
		if output, err := exec.Command("cmd.exe", "/c", "mklink", "/J", junction, source).CombinedOutput(); err != nil {
			t.Fatalf("create directory junction: %v: %s", err, output)
		}
		assertRejected(junction)
	}
	caseAlias := filepath.Join(root, strings.ToLower(filepath.Base(source)))
	if _, err := os.Stat(caseAlias); err == nil {
		assertRejected(caseAlias)
	} else {
		t.Log("filesystem distinguishes directory name case")
	}
	independent := filepath.Join(root, "independent")
	if err := os.Mkdir(independent, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Fork(ctx, state.ID, state.Revision, state.CheckpointID, independent); err != nil {
		t.Fatalf("fork to independent directory: %v", err)
	}
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	assertRejected(independent)
}
