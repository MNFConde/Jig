package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"jig/core"
	"jig/session"
)

func TestClassifyWrappedErrors(t *testing.T) {
	tests := []struct {
		err  error
		code int
		kind string
	}{
		{core.ErrInvalidPlan, 1, "invalid_plan"},
		{session.ErrNotFound, 2, "not_found"},
		{session.ErrInvalid, 2, "invalid_request"},
		{session.ErrConflict, 3, "conflict"},
		{session.ErrPending, 4, "pending_confirmation"},
		{session.ErrContextUnavailable, 2, "context_unavailable"},
		{errors.New("unexpected"), 1, "execution_error"},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			code, kind := classifyError(fmt.Errorf("wrapped: %w", tt.err))
			if code != tt.code || kind != tt.kind {
				t.Fatalf("got (%d, %q), want (%d, %q)", code, kind, tt.code, tt.kind)
			}
		})
	}
}

func TestEditorListenAddressRequiresLoopback(t *testing.T) {
	for _, tt := range []struct {
		address string
		valid   bool
	}{
		{"localhost:8080", true}, {"LOCALHOST:0", true}, {"127.0.0.1:1", true},
		{"[::1]:1", true}, {"0.0.0.0:1", false}, {"example.com:1", false},
		{":8080", false}, {"127.0.0.1", false},
	} {
		err := validateEditorListenAddress(tt.address)
		if (err == nil) != tt.valid {
			t.Errorf("address %q valid=%v: %v", tt.address, tt.valid, err)
		}
		if err != nil && !errors.Is(err, session.ErrInvalid) {
			t.Errorf("address %q: error is not invalid request: %v", tt.address, err)
		}
	}
}

func TestExplicitEditorAssetsRequireIndex(t *testing.T) {
	dir := t.TempDir()
	if _, err := resolveEditorAssets(dir); err == nil {
		t.Fatal("empty asset directory should fail")
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("editor"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := resolveEditorAssets(dir)
	if err != nil || got != dir {
		t.Fatalf("assets = %q, %v; want %q", got, err, dir)
	}
}

func TestResolveEditorAssetsFindsWorkingDirectoryBuildAndReportsMissing(t *testing.T) {
	root := t.TempDir()
	assets := filepath.Join(root, "web", "dist")
	if err := os.MkdirAll(assets, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "index.html"), []byte("editor"), 0600); err != nil {
		t.Fatal(err)
	}
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(previous) }()
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	got, err := resolveEditorAssets("")
	if err != nil || got != assets {
		t.Fatalf("working-directory assets = %q, %v; want %q", got, err, assets)
	}
	empty := filepath.Join(root, "empty")
	if err := os.Mkdir(empty, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(empty); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveEditorAssets(""); err == nil || !strings.Contains(err.Error(), "editor assets not found") {
		t.Fatalf("missing build error = %v", err)
	}
}

func TestWriteResponseJSONL(t *testing.T) {
	events := []session.Event{{Type: "first", Seq: 1}, {Type: "second", Seq: 2}}
	var out bytes.Buffer
	if err := writeResponse(&out, response{Status: "paused", Events: &events}, true); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want two events and a result: %s", len(lines), out.String())
	}
	var result struct {
		Type   string `json:"type"`
		Status string `json:"status"`
		Events any    `json:"events"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &result); err != nil {
		t.Fatal(err)
	}
	if result.Type != "result" || result.Status != "paused" || result.Events != nil {
		t.Fatalf("unexpected final result: %+v", result)
	}
}

type errorWriter struct{}

func (errorWriter) Write([]byte) (int, error) { return 0, errors.New("output unavailable") }

func TestWriteResponsePropagatesWriteErrors(t *testing.T) {
	events := []session.Event{{Type: "event"}}
	for _, jsonl := range []bool{false, true} {
		if err := writeResponse(errorWriter{}, response{Status: "paused", Events: &events}, jsonl); err == nil {
			t.Fatalf("jsonl=%v: expected write error", jsonl)
		}
	}
}

func TestRunRejectsInvalidArgumentsAsJSON(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"unknown command", []string{"session", "unknown"}},
		{"missing session", []string{"session", "status"}},
		{"missing revision", []string{"session", "step", "--session", "id"}},
		{"missing failure session", []string{"session", "failure"}},
		{"missing confirmation", []string{"session", "confirm"}},
		{"missing retry revision", []string{"session", "retry", "--session", "id"}},
		{"unsupported format", []string{"--format", "jsonl", "session", "status"}},
		{"missing workflow file", []string{"workflow", "validate", "missing-workflow.json"}},
		{"empty server address", []string{"serve", "--listen", ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(t.Context(), tt.args, &stdout, &stderr); code != 2 {
				t.Fatalf("exit=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			var got response
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("decode response %q: %v", stdout.String(), err)
			}
			if got.Status != "error" || got.Error == nil || got.Error.Code != "invalid_request" {
				t.Fatalf("unexpected response: %+v", got)
			}
		})
	}
}

func TestCommandsPropagateServiceOpenFailures(t *testing.T) {
	want := errors.New("store unavailable")
	open := func(context.Context) (*core.Service, error) { return nil, want }
	wrap := func(cmd *cobra.Command, action action) {
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			_, err := action(cmd.Context(), args)
			return err
		}
	}
	resultFile := filepath.Join(t.TempDir(), "result.json")
	if err := os.WriteFile(resultFile, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"create"},
		{"status", "--session", "id"},
		{"add", "--session", "id", "--revision", "0", "--text", "text"},
		{"step", "--session", "id", "--revision", "0"},
		{"resume", "--session", "id", "--revision", "0"},
		{"events", "--session", "id"},
		{"failure", "--session", "id"},
		{"confirm", "--session", "id", "--revision", "0", "--action", "1:test", "--result", resultFile},
		{"retry", "--session", "id", "--revision", "0"},
		{"checkpoints", "--session", "id"},
		{"rewind", "--session", "id", "--revision", "0"},
		{"fork", "--session", "id", "--revision", "0"},
		{"compress", "--session", "id", "--revision", "0"},
		{"sources", "--session", "id", "--summary", "summary"},
	} {
		t.Run(args[0], func(t *testing.T) {
			cmd := sessionCommands(open, wrap)
			cmd.SetArgs(args)
			cmd.SetErr(&bytes.Buffer{})
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true
			if err := cmd.Execute(); !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}
		})
	}
}
