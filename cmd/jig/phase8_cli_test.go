package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

// Exercise the public CLI adapter with a persistent database across separate invocations.
func TestCLIWorkflowSessionAndHistory(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "state.db")
	invoke := func(want int, args ...string) response {
		t.Helper()
		var out, stderr bytes.Buffer
		code := run(t.Context(), append([]string{"--db", db}, args...), &out, &stderr)
		if code != want {
			t.Fatalf("%v: code %d want %d: %s %s", args, code, want, out.String(), stderr.String())
		}
		var result response
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatalf("%v: %v %s", args, err, out.String())
		}
		return result
	}
	workflow := filepath.Join("..", "..", "examples", "quickstart.json")
	valid := invoke(0, "workflow", "validate", workflow)
	published := invoke(0, "workflow", "publish", workflow)
	if valid.WorkflowVersion != published.WorkflowVersion || valid.WorkflowVersion == "" {
		t.Fatalf("versions: %+v %+v", valid, published)
	}
	created := invoke(0, "session", "create", "--workdir", dir)
	id := created.SessionID
	added := invoke(0, "session", "add", "--session", id, "--revision", "0", "--text", "inspect")
	paused := invoke(0, "session", "step", "--session", id, "--revision", strconv.FormatInt(*added.Revision, 10))
	if paused.Status != "paused" {
		t.Fatalf("step: %+v", paused)
	}
	status := invoke(0, "session", "status", "--session", id)
	events := invoke(0, "session", "events", "--session", id)
	if status.CheckpointID != paused.CheckpointID || events.Events == nil || len(*events.Events) == 0 {
		t.Fatalf("status=%+v events=%+v", status, events)
	}
	checkpoints := invoke(0, "session", "checkpoints", "--session", id)
	if checkpoints.Checkpoints == nil || len(*checkpoints.Checkpoints) < 2 {
		t.Fatalf("checkpoints: %+v", checkpoints)
	}
	compressed := invoke(0, "session", "compress", "--session", id, "--revision", strconv.FormatInt(*paused.Revision, 10), "--text", "summary")
	sources := invoke(0, "session", "sources", "--session", id, "--summary", compressed.SummaryID)
	if sources.Sources == nil || len(*sources.Sources) != 1 || (*sources.Sources)[0].Text != "inspect" {
		t.Fatalf("sources: %+v", sources)
	}
	completed := invoke(0, "session", "resume", "--session", id, "--revision", strconv.FormatInt(*compressed.Revision, 10))
	if completed.Status != "completed" {
		t.Fatalf("resume: %+v", completed)
	}
	conflict := invoke(3, "session", "add", "--session", id, "--revision", "0", "--text", "stale")
	if conflict.Error == nil || conflict.Error.Code != "conflict" {
		t.Fatalf("stale revision: %+v", conflict)
	}
}

func TestCLIFailedModelRequiresExplicitRetry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"unauthorized"}}`))
	}))
	defer server.Close()
	t.Setenv("JIG_MODEL", "test-model")
	t.Setenv("JIG_MODEL_BASE_URL", server.URL+"/v1")
	dir := t.TempDir()
	db := filepath.Join(dir, "state.db")
	invoke := func(want int, args ...string) response {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := run(t.Context(), append([]string{"--db", db}, args...), &out, &stderr); code != want {
			t.Fatalf("%v code=%d out=%s err=%s", args, code, out.String(), stderr.String())
		}
		var result response
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	created := invoke(0, "session", "create", "--workdir", dir)
	failed := invoke(1, "session", "step", "--session", created.SessionID, "--revision", "0")
	if failed.Status != "failed" || failed.Revision == nil {
		t.Fatalf("failure=%+v", failed)
	}
	diagnosis := invoke(0, "session", "failure", "--session", created.SessionID)
	if diagnosis.Failure == nil || !slices.Contains(diagnosis.Failure.Recovery, "retry") || diagnosis.Diagnostic == "" {
		t.Fatalf("diagnosis=%+v", diagnosis)
	}
	retry := invoke(0, "session", "retry", "--session", created.SessionID, "--revision", strconv.FormatInt(*failed.Revision, 10))
	if retry.Status != "ready" || *retry.Revision <= *failed.Revision {
		t.Fatalf("retry=%+v", retry)
	}
}
