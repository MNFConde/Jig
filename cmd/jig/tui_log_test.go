package main

import (
	"bytes"
	"errors"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTUILogRoutesAndRedactsRuntimeOutput(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, dir)
	}
	var terminal bytes.Buffer
	previousOutput := log.Writer()
	log.SetOutput(&terminal)
	t.Cleanup(func() { log.SetOutput(previousOutput) })
	_, finish, err := startTUILog(&terminal)
	if err != nil {
		t.Fatal(err)
	}
	slog.Info("jig model call", "status", "error", "error_code", "model_request_failed", "path", "sensitive-model-path")
	log.Print("sensitive-dependency-response")
	activeOutput := terminal.String()
	finish(errors.New("sensitive-exit-error"))
	if activeOutput != "" {
		t.Fatalf("runtime log reached the terminal: %q", activeOutput)
	}
	files, err := filepath.Glob(filepath.Join(dir, "jig-tui-*.log"))
	if err != nil || len(files) != 1 {
		t.Fatalf("log files: %v, %v", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"model_request_failed", "dependency warning", "jig tui exited with error"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("log is missing %q: %s", want, data)
		}
	}
	if strings.Contains(string(data), "sensitive-") || !strings.Contains(terminal.String(), files[0]) {
		t.Fatalf("unsafe log or missing log path: %s / %s", data, terminal.String())
	}
	log.Print("restored")
	if !strings.Contains(terminal.String(), "restored") {
		t.Fatal("standard logger output was not restored")
	}
}

func TestTUILogReportsUnusableTempDirectory(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, missing)
	}
	_, _, err := startTUILog(&bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "系统临时目录") {
		t.Fatalf("expected actionable log creation error, got %v", err)
	}
}
