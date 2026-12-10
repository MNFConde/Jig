package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jig/workflow"
)

func TestDefaultWorkflowInitializationAndModelBinding(t *testing.T) {
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "state.db")
	dir := t.TempDir()
	svc, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.SetDefaultModel(&workflow.ModelConfig{Model: "first", BaseURL: "http://localhost/v1"})
	first, err := svc.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	active, err := svc.ActiveWorkflow(ctx)
	if err != nil || active.Model != nil {
		t.Fatalf("active=%+v err=%v", active, err)
	}
	initial, err := svc.Workflow(ctx, first.ID)
	if err != nil || initial.Model == nil || initial.Model.Model != "first" {
		t.Fatalf("initial=%+v err=%v", initial, err)
	}
	svc.SetDefaultModel(&workflow.ModelConfig{Model: "second", BaseURL: "http://localhost/v1"})
	second, err := svc.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if first.WorkflowVersion == second.WorkflowVersion {
		t.Fatal("model change did not create a new snapshot")
	}
	initial, err = svc.Workflow(ctx, first.ID)
	if err != nil || initial.Model.Model != "first" {
		t.Fatal("old session changed", err)
	}
	if _, err := svc.RestoreDefaultWorkflow(ctx); err != nil {
		t.Fatal(err)
	}
	initial, err = svc.Workflow(ctx, first.ID)
	if err != nil || initial.Model.Model != "first" {
		t.Fatal("restore changed old session", err)
	}
}

func TestDefaultModelUpdatesAreAtomicWithConcurrentSessionCreation(t *testing.T) {
	ctx := context.Background()
	svc, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	dir := t.TempDir()
	svc.SetDefaultModel(&workflow.ModelConfig{Model: "initial", BaseURL: "http://example.test/initial"})

	const creates = 12
	states := make(chan string, creates)
	errs := make(chan error, creates+1)
	var group sync.WaitGroup
	group.Add(creates + 1)
	for range creates {
		go func() {
			defer group.Done()
			state, err := svc.Create(ctx, dir)
			if err != nil {
				errs <- err
				return
			}
			states <- state.ID
		}()
	}
	go func() {
		defer group.Done()
		for i := range 24 {
			value := fmt.Sprintf("model-%d", i)
			svc.SetDefaultModel(&workflow.ModelConfig{Model: value, BaseURL: "http://example.test/" + value})
		}
	}()
	group.Wait()
	close(states)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	for id := range states {
		definition, err := svc.Workflow(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if definition.Model == nil || definition.Model.BaseURL != "http://example.test/"+definition.Model.Model {
			t.Fatalf("created session got a torn model configuration: %+v", definition.Model)
		}
	}
}

func TestConcurrentDefaultInitializationAndCustomPublish(t *testing.T) {
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "state.db")
	dir := t.TempDir()
	a, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	custom := []byte(`{"schema_version":1,"start":"plan","steps":["one"],"nodes":[{"id":"plan","kind":"plan","prompt":"plan"},{"id":"split","kind":"split","prompt":"split"},{"id":"work","kind":"agent","prompt":"work"},{"id":"step_end","kind":"step_end"},{"id":"finish","kind":"finish"}],"edges":[{"from":"plan","to":"split","when":"next"},{"from":"split","to":"work","when":"next"},{"from":"work","to":"step_end","when":"next"},{"from":"step_end","to":"work","when":"more_steps"},{"from":"step_end","to":"finish","when":"done"}]}`)
	var wg sync.WaitGroup
	var createErr, publishErr error
	var pub Publication
	wg.Add(2)
	go func() { defer wg.Done(); _, createErr = a.Create(ctx, dir) }()
	go func() { defer wg.Done(); pub, publishErr = b.PublishWorkflow(ctx, custom) }()
	wg.Wait()
	if createErr != nil || publishErr != nil {
		t.Fatalf("create=%v publish=%v", createErr, publishErr)
	}
	active, err := a.ActiveWorkflow(ctx)
	if err != nil || active.Version != pub.Version {
		t.Fatalf("active=%s published=%s err=%v", active.Version, pub.Version, err)
	}
	a.SetDefaultModel(&workflow.ModelConfig{Model: "ignored", BaseURL: "http://localhost/v1"})
	state, err := a.Create(ctx, dir)
	if err != nil || state.WorkflowVersion != pub.Version {
		t.Fatalf("state=%+v err=%v", state, err)
	}
	reopened, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	restored, err := reopened.Workflow(ctx, state.ID)
	if err != nil || restored.Version != pub.Version {
		t.Fatalf("reopened=%+v err=%v", restored, err)
	}
}

func TestRecentSessionsSurviveReopen(t *testing.T) {
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "state.db")
	dir := t.TempDir()
	svc, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	first, err := svc.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	svc, err = Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	items, err := svc.RecentSessions(ctx)
	if err != nil || len(items) != 2 || items[0].ID != second.ID || items[1].ID != first.ID || items[1].WorkDir != dir {
		t.Fatalf("sessions=%+v err=%v", items, err)
	}
	if got, err := svc.Status(ctx, first.ID); err != nil || got.WorkflowVersion != first.WorkflowVersion {
		t.Fatalf("reopened=%+v err=%v", got, err)
	}
}

func TestModelCredentialFailureRequiresExplicitRetry(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer corrected" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"message":"private-upstream-response","type":"authentication_error"}}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "Node: split") {
			writeMockModelMessage(w, `{"steps":[{"id":"inspect","title":"Inspect"}]}`)
			return
		}
		writeMockModelMessage(w, "Done.")
	}))
	defer server.Close()
	t.Setenv("JIG_TEST_RECOVERY_KEY", "expired")
	svc, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.SetDefaultModel(&workflow.ModelConfig{Model: "mock", BaseURL: server.URL + "/v1", APIKeyEnv: "JIG_TEST_RECOVERY_KEY", TimeoutMS: 1000})
	state, err := svc.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	failed, err := svc.Advance(ctx, state.ID, state.Revision)
	if err == nil || failed.Status != "failed" {
		t.Fatalf("failure=%+v err=%v", failed, err)
	}
	failure, err := svc.Failure(ctx, state.ID)
	if err != nil || len(failure.Events) == 0 || !strings.Contains(string(failure.Events[0].Data), "model_request_failed") || !slices.Contains(failure.Recovery, "retry") {
		t.Fatalf("failure=%+v err=%v", failure, err)
	}
	if !strings.Contains(string(failure.Events[0].Data), "authentication") || strings.Contains(string(failure.Events[0].Data), "private-upstream-response") {
		t.Fatalf("unsafe or unhelpful authentication diagnostic: %s", failure.Events[0].Data)
	}
	before := calls.Load()
	t.Setenv("JIG_TEST_RECOVERY_KEY", "corrected")
	if _, err := svc.Advance(ctx, state.ID, failed.Revision); err == nil || calls.Load() != before {
		t.Fatal("failed session retried without authorization")
	}
	retry, err := svc.Retry(ctx, state.ID, failed.Revision, "")
	if err != nil {
		t.Fatal(err)
	}
	result, err := svc.Advance(ctx, state.ID, retry.Revision)
	if err != nil || (result.Status != "paused" && result.Status != "completed") || calls.Load() <= before {
		t.Fatalf("result=%+v err=%v calls=%d", result, err, calls.Load())
	}
}

func TestUnreachableModelLeavesRecoverableFailure(t *testing.T) {
	ctx := t.Context()
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	address := server.URL
	server.Close()
	svc, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.SetDefaultModel(&workflow.ModelConfig{Model: "mock", BaseURL: address + "/v1", TimeoutMS: 1000})
	state, err := svc.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	failed, err := svc.Advance(ctx, state.ID, state.Revision)
	if err == nil || failed.Status != "failed" {
		t.Fatalf("state=%+v err=%v", failed, err)
	}
	failure, err := svc.Failure(ctx, state.ID)
	if err != nil || len(failure.Events) == 0 || !strings.Contains(string(failure.Events[0].Data), "model_request_failed") || !slices.Contains(failure.Recovery, "retry") {
		t.Fatalf("failure=%+v err=%v", failure, err)
	}
}

func TestMissingBoundCredentialDoesNotAdvanceSession(t *testing.T) {
	ctx := t.Context()
	t.Setenv("JIG_MISSING_BOUND_CREDENTIAL", "")
	svc, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.SetDefaultModel(&workflow.ModelConfig{Model: "mock", BaseURL: "http://127.0.0.1:1/v1", APIKeyEnv: "JIG_MISSING_BOUND_CREDENTIAL", TimeoutMS: 1000})
	state, err := svc.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Advance(ctx, state.ID, state.Revision)
	if err == nil || !strings.Contains(err.Error(), "model.api_key_env") || !strings.Contains(err.Error(), "JIG_MISSING_BOUND_CREDENTIAL") {
		t.Fatalf("missing credential diagnostic: %v", err)
	}
	current, err := svc.Status(ctx, state.ID)
	if err != nil || current.Revision != state.Revision || current.Status != state.Status {
		t.Fatalf("state changed: %+v, %v", current, err)
	}
}

func TestCancelledModelRequestDoesNotCommitSuccess(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
	}))
	defer server.Close()
	defer close(release)
	svc, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.SetDefaultModel(&workflow.ModelConfig{Model: "mock", BaseURL: server.URL + "/v1", TimeoutMS: 10000})
	state, err := svc.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { _, err := svc.Advance(runCtx, state.ID, state.Revision); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("request ended before model started: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("model request did not start")
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled request reported success")
	}
	current, err := svc.Status(ctx, state.ID)
	if err != nil || current.Status == "completed" {
		t.Fatalf("state=%+v err=%v", current, err)
	}
}
