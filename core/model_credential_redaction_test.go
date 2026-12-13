package core

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"jig/modeladapter"
	"jig/workflow"
)

func TestCredentialValueStaysOutOfSnapshotsDatabaseAndFailureArtifacts(t *testing.T) {
	const ref = "JIG_TEST_PERSISTED_MODEL_KEY"
	const secret = "credential-persistence-sensitive-sentinel"
	t.Setenv(ref, secret)
	var authorized atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorized.Store(r.Header.Get("Authorization") == "Bearer "+secret)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, secret)
	}))
	defer server.Close()

	root := t.TempDir()
	database := filepath.Join(root, "state.db")
	workDir := filepath.Join(root, "work")
	if err := os.Mkdir(workDir, 0700); err != nil {
		t.Fatal(err)
	}
	service, err := Open(t.Context(), database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetDefaultModel(&workflow.ModelConfig{
		Model: "mock", BaseURL: server.URL + "/v1", APIKeyEnv: ref, TimeoutMS: 1000,
	})
	state, err := service.Create(t.Context(), workDir)
	if err != nil {
		_ = service.Close()
		t.Fatal(err)
	}
	definition, err := service.Workflow(t.Context(), state.ID)
	if err != nil {
		_ = service.Close()
		t.Fatal(err)
	}
	snapshot, err := json.Marshal(definition)
	if err != nil || strings.Contains(string(snapshot), secret) || !strings.Contains(string(snapshot), ref) {
		_ = service.Close()
		t.Fatal("pinned workflow snapshot did not keep only the credential reference")
	}

	var logs strings.Builder
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })
	failed, advanceErr := service.Advance(t.Context(), state.ID, state.Revision)
	if !errors.Is(advanceErr, modeladapter.ErrModelRequest) || failed.Status != "failed" || !authorized.Load() {
		_ = service.Close()
		t.Fatal("credential-authenticated model failure did not reach the durable failure path")
	}
	failure, err := service.Failure(t.Context(), state.ID)
	if err != nil {
		_ = service.Close()
		t.Fatal("could not read the durable failure record")
	}
	events, err := json.Marshal(failure.Events)
	if err != nil {
		_ = service.Close()
		t.Fatal("could not encode the durable failure record")
	}
	if strings.Contains(advanceErr.Error(), secret) || strings.Contains(failed.Diagnostic, secret) || strings.Contains(string(events), secret) || strings.Contains(logs.String(), secret) {
		_ = service.Close()
		t.Fatal("credential value leaked into a model failure artifact")
	}
	assertNoCredentialFiles(t, root, secret)
	if err := service.Close(); err != nil {
		t.Fatal("could not close the test database")
	}
	assertNoCredentialFiles(t, root, secret)
}

func assertNoCredentialFiles(t *testing.T, root, secret string) {
	t.Helper()
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(content), secret) {
			t.Errorf("credential value leaked into persisted file %s", filepath.Base(path))
		}
		return nil
	}); err != nil {
		t.Fatal("could not inspect test persistence artifacts")
	}
}
