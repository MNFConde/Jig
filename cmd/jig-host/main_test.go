package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostArguments(t *testing.T) {
	base := t.TempDir()
	wf := filepath.Join(base, "workflow")
	policy := filepath.Join(base, "policy")
	args := []string{"-dir", base, "-state", filepath.Join(base, "state"), "-crush", "relative", "-workflow", wf}
	check := func(args []string, want string) {
		t.Helper()
		err := run(t.Context(), args)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("unexpected diagnostic: %v", err)
		}
	}
	check(nil, "missing")
	check(args, "cannot read")
	if err := os.WriteFile(wf, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	args = append(args, "-commands", policy)
	check(args, "command policy")
	if err := os.WriteFile(policy, []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	check(args, "host unavailable")
	args[3] = wf
	check(args, "state directory")
}

func TestEditArgumentsRequirePair(t *testing.T) {
	base := t.TempDir()
	baseArgs := []string{
		"-dir", base,
		"-state", filepath.Join(base, "state"),
		"-crush", filepath.Join(base, "crush.sock"),
		"-workflow", filepath.Join(base, "workflow.json"),
	}
	for _, extra := range [][]string{
		{"-edit", filepath.Join(base, "main.go")},
		{"-writer", "coder"},
	} {
		args := append(append([]string(nil), baseArgs...), extra...)
		err := run(t.Context(), args)
		if err == nil || !strings.Contains(err.Error(), "-edit and -writer must be provided together") {
			t.Fatalf("run(%v) error = %v, want paired edit/writer diagnostic", args, err)
		}
	}
}

func TestPairedEditArgumentsAreAccepted(t *testing.T) {
	base := t.TempDir()
	wf := filepath.Join(base, "workflow.json")
	if err := os.WriteFile(wf, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{
		"-dir", base,
		"-state", filepath.Join(base, "state"),
		"-crush", "relative",
		"-workflow", wf,
		"-edit", filepath.Join(base, "main.go"),
		"-writer", "coder",
	}
	err := run(t.Context(), args)
	if err == nil || !strings.Contains(err.Error(), "host unavailable") {
		t.Fatalf("run(%v) error = %v, want host invocation", args, err)
	}
}
