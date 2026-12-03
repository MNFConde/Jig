package jig

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jig/modeladapter"
	"jig/workflow"
)

func TestResumeReusesDurableCommandResult(t *testing.T) {
	ctx := t.Context()
	t.Setenv("JIG_COMMAND_HELPER", "append")
	workDir := t.TempDir()
	db := filepath.Join(workDir, "state.db")
	service, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	input, err := os.ReadFile("examples/two-step.json")
	if err != nil {
		t.Fatal(err)
	}
	var definition workflow.Definition
	if err := json.Unmarshal(input, &definition); err != nil {
		t.Fatal(err)
	}
	foundCommand := false
	for i := range definition.Nodes {
		if definition.Nodes[i].Kind == workflow.KindCommand {
			definition.Nodes[i].Argv = commandHelperNode(5000).Argv
			foundCommand = true
		}
	}
	if !foundCommand {
		t.Fatal("example workflow has no command node")
	}
	input, err = json.Marshal(definition)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PublishWorkflow(ctx, input); err != nil {
		t.Fatal(err)
	}
	start, err := service.Create(ctx, workDir)
	if err != nil {
		t.Fatal(err)
	}
	interrupted := errors.New("review interrupted after verification result was saved")
	service.agent = func(ctx context.Context, input workflow.AgentInput) (string, error) {
		if input.NodeID == "review" {
			return "", interrupted
		}
		return workflow.FixedAgent(ctx, input)
	}
	if _, err := service.Advance(ctx, start.ID, start.Revision); !errors.Is(err, interrupted) {
		t.Fatalf("advance should fail before the checkpoint: %v", err)
	}
	before, err := service.Status(ctx, start.ID)
	if err != nil || before.CheckpointID != start.CheckpointID || before.Revision != start.Revision {
		t.Fatalf("unexpected committed position after interruption: %+v (%v)", before, err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	resumed, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resumed.Close() })
	after, err := resumed.Advance(ctx, start.ID, start.Revision)
	if err != nil || after.Status != "paused" || after.Revision != start.Revision+1 {
		t.Fatalf("expected recovery to finish the first step: %+v (%v)", after, err)
	}
	log, err := os.ReadFile(filepath.Join(workDir, "checks.log"))
	if err != nil || string(log) != "verified\n" {
		t.Fatalf("expected one verification command execution: %q (%v)", log, err)
	}
}

func TestPhase2Schema3PausedCheckpointCompressesBeforeResume(t *testing.T) {
	ctx := t.Context()
	fixture, err := os.ReadFile("testdata/phase2-paused-schema3.db")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	db := filepath.Join(root, "legacy.db")
	workDir := filepath.Join(root, "workdir")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "checks.log"), []byte("verified\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, fixture, 0600); err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 3 {
		t.Fatalf("fixture schema=%d, want 3", version)
	}
	if _, err := conn.ExecContext(ctx, "UPDATE sessions SET work_dir=? WHERE session_id=?", workDir, "d8af599fb6b654598f51a9d19fd7637e"); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	modelCalls := 0
	service, err := OpenWithAgent(ctx, db, func(context.Context, workflow.AgentInput) (string, error) { modelCalls++; return "unexpected", nil })
	if err != nil {
		t.Fatal(err)
	}
	state, err := service.Status(ctx, "d8af599fb6b654598f51a9d19fd7637e")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != "paused" || state.Revision != 2 {
		t.Fatalf("legacy state=%+v", state)
	}
	before, err := os.ReadFile(filepath.Join(workDir, "checks.log"))
	if err != nil {
		t.Fatal(err)
	}
	compressed, summaryID, err := service.Compress(ctx, state.ID, state.Revision, "summary for old phase2 session")
	if err != nil || compressed.Revision != 3 || compressed.Status != "paused" {
		t.Fatalf("compression=%+v summary=%q err=%v", compressed, summaryID, err)
	}
	if modelCalls != 0 {
		t.Fatalf("compression invoked agent %d times", modelCalls)
	}
	after, err := os.ReadFile(filepath.Join(workDir, "checks.log"))
	if err != nil || string(after) != string(before) {
		t.Fatalf("compression changed command output %q err=%v", after, err)
	}
	sources, err := service.store.Sources(ctx, state.ID, summaryID)
	if err != nil || len(sources) != 1 || sources[0].Text != "Old session input" {
		t.Fatalf("legacy sources=%+v err=%v", sources, err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	var resumedInput []string
	service, err = OpenWithAgent(ctx, db, func(ctx context.Context, input workflow.AgentInput) (string, error) {
		if input.NodeID == "explore" {
			resumedInput = append([]string(nil), input.Messages...)
		}
		return workflow.FixedAgent(ctx, input)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	completed, err := service.Advance(ctx, state.ID, compressed.Revision)
	if err != nil || completed.Status != "completed" {
		t.Fatalf("legacy resume=%+v err=%v", completed, err)
	}
	joined := strings.Join(resumedInput, "\n")
	if strings.Contains(joined, "Old session input") || !strings.Contains(joined, "summary for old phase2 session") {
		t.Fatalf("legacy resumed model context=%q", joined)
	}
	log, err := os.ReadFile(filepath.Join(workDir, "checks.log"))
	if err != nil || string(log) != "verified\nverified\n" {
		t.Fatalf("legacy command log=%q err=%v", log, err)
	}
}

func TestCompressionSourcesAndNewProcessUseSummaryWithoutRepeatingActions(t *testing.T) {
	ctx := t.Context()
	workDir := t.TempDir()
	db := filepath.Join(t.TempDir(), "state.db")
	service, err := OpenWithAgent(ctx, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	definition, err := os.ReadFile("examples/two-step.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PublishWorkflow(ctx, definition); err != nil {
		t.Fatal(err)
	}
	state, err := service.Create(ctx, workDir)
	if err != nil {
		t.Fatal(err)
	}
	state, err = service.Append(ctx, state.ID, state.Revision, "same user text")
	if err != nil {
		t.Fatal(err)
	}
	state, err = service.Append(ctx, state.ID, state.Revision, "same user text")
	if err != nil {
		t.Fatal(err)
	}
	first, err := service.Advance(ctx, state.ID, state.Revision)
	if err != nil || first.Status != "paused" {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	appended, err := service.Append(ctx, first.ID, first.Revision, "added while paused")
	if err != nil {
		t.Fatal(err)
	}
	compressed, summaryID, err := service.Compress(ctx, appended.ID, appended.Revision, "Condensed request details.")
	if err != nil || compressed.Revision != appended.Revision+1 {
		t.Fatalf("compress=%+v id=%q err=%v", compressed, summaryID, err)
	}
	sources, err := service.store.Sources(ctx, state.ID, summaryID)
	if err != nil || len(sources) != 3 || sources[0].Text != "same user text" || sources[1].Text != "same user text" || sources[2].Text != "added while paused" || sources[0].Seq >= sources[1].Seq || sources[1].Seq >= sources[2].Seq {
		t.Fatalf("sources=%+v err=%v", sources, err)
	}
	forked, err := service.Fork(ctx, compressed.ID, compressed.Revision, compressed.CheckpointID, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	forkSources, err := service.store.Sources(ctx, forked.ID, summaryID)
	if err != nil || len(forkSources) != 3 || forkSources[0].Text != "same user text" || forkSources[2].Text != "added while paused" {
		t.Fatalf("fork sources=%+v err=%v", forkSources, err)
	}
	rewound, err := service.Rewind(ctx, compressed.ID, compressed.Revision, compressed.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	rewindSources, err := service.store.Sources(ctx, rewound.ID, summaryID)
	if err != nil || len(rewindSources) != 3 {
		t.Fatalf("rewind sources=%+v err=%v", rewindSources, err)
	}
	added, err := service.Append(ctx, rewound.ID, rewound.Revision, "fresh follow-up")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	var resumedInput []string
	service, err = OpenWithAgent(ctx, db, func(ctx context.Context, input workflow.AgentInput) (string, error) {
		if input.NodeID == "explore" {
			resumedInput = append([]string(nil), input.Messages...)
		}
		return workflow.FixedAgent(ctx, input)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	completed, err := service.Advance(ctx, added.ID, added.Revision)
	if err != nil || completed.Status != "completed" {
		t.Fatalf("resume=%+v err=%v", completed, err)
	}
	joined := strings.Join(resumedInput, "\n")
	if strings.Contains(joined, "same user text") || strings.Contains(joined, "added while paused") || !strings.Contains(joined, "Condensed request details.") || !strings.Contains(joined, "fresh follow-up") {
		t.Fatalf("resumed model context=%q", joined)
	}
	log, err := os.ReadFile(filepath.Join(workDir, "checks.log"))
	if err != nil || string(log) != "verified\nverified\n" {
		t.Fatalf("action executions=%q err=%v", log, err)
	}
	_, allEvents, err := service.ReadEvents(ctx, state.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	compressions, originalMessages := 0, 0
	for _, event := range allEvents {
		if event.Type == "context_compressed" {
			compressions++
		}
		if event.Type == "message" {
			originalMessages++
		}
	}
	if compressions != 1 || originalMessages != 4 {
		t.Fatalf("compression events=%d original messages=%d", compressions, originalMessages)
	}
}

func TestReadyCompressionThenAppendKeepsOnlySummaryAndNewMessage(t *testing.T) {
	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "ready-compress.db")
	workDir := t.TempDir()
	service, err := OpenWithAgent(ctx, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	definition, err := os.ReadFile("examples/two-step.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PublishWorkflow(ctx, definition); err != nil {
		t.Fatal(err)
	}
	state, err := service.Create(ctx, workDir)
	if err != nil {
		t.Fatal(err)
	}
	state, err = service.Append(ctx, state.ID, state.Revision, "ready original text")
	if err != nil {
		t.Fatal(err)
	}
	compressed, _, err := service.Compress(ctx, state.ID, state.Revision, "ready summary")
	if err != nil {
		t.Fatal(err)
	}
	state, err = service.Append(ctx, compressed.ID, compressed.Revision, "after ready compression")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	var planMessages []string
	service, err = OpenWithAgent(ctx, db, func(ctx context.Context, input workflow.AgentInput) (string, error) {
		if input.NodeID == "plan" {
			planMessages = append([]string(nil), input.Messages...)
		}
		return workflow.FixedAgent(ctx, input)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	paused, err := service.Advance(ctx, state.ID, state.Revision)
	if err != nil || paused.Status != "paused" {
		t.Fatalf("advance=%+v err=%v", paused, err)
	}
	joined := strings.Join(planMessages, "\n")
	if strings.Contains(joined, "ready original text") || !strings.Contains(joined, "ready summary") || !strings.Contains(joined, "after ready compression") {
		t.Fatalf("ready resumed context=%q", joined)
	}
}

func TestTypedModelFailureIsDurableAndExplicitlyRetryable(t *testing.T) {
	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "state.db")
	workDir := t.TempDir()
	service, err := OpenWithAgent(ctx, db, func(ctx context.Context, input workflow.AgentInput) (string, error) {
		if input.NodeID == "review" {
			return "", fmt.Errorf("mock timeout: %w", modeladapter.ErrModelTimeout)
		}
		return workflow.FixedAgent(ctx, input)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PublishWorkflow(ctx, generatedPlanWorkflow(t)); err != nil {
		t.Fatal(err)
	}
	state, err := service.Create(ctx, workDir)
	if err != nil {
		t.Fatal(err)
	}
	failed, err := service.Advance(ctx, state.ID, state.Revision)
	if !errors.Is(err, modeladapter.ErrModelTimeout) || failed.Status != "failed" || failed.Revision != 1 {
		t.Fatalf("typed failure=%+v err=%v", failed, err)
	}
	failure, err := service.Failure(ctx, state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(failure.Events) != 1 || failure.Events[0].NodeID != "review" || failure.Events[0].Step != 1 || !strings.Contains(string(failure.Events[0].Data), "model_timeout") {
		t.Fatalf("failure diagnostic=%+v", failure)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	service, err = OpenWithAgent(ctx, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	retry, err := service.Retry(ctx, state.ID, failed.Revision, "")
	if err != nil || retry.Revision != 2 || retry.Status != "ready" {
		t.Fatalf("retry=%+v err=%v", retry, err)
	}
	completed, err := service.Advance(ctx, state.ID, retry.Revision)
	if err != nil || completed.Status != "completed" {
		t.Fatalf("resumed=%+v err=%v", completed, err)
	}
}

func TestRewindPlanSurvivesModelFailureAndRetry(t *testing.T) {
	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "state.db")
	splitCalls := 0
	reviewCalls := 0
	service, err := OpenWithAgent(ctx, db, func(_ context.Context, input workflow.AgentInput) (string, error) {
		switch input.Kind {
		case workflow.KindSplit:
			splitCalls++
			return `{"steps":[{"id":"one","title":"One"},{"id":"two","title":"Two"},{"id":"three","title":"Three"}]}`, nil
		case workflow.KindAgent:
			reviewCalls++
			if reviewCalls == 3 || reviewCalls == 4 {
				return "", fmt.Errorf("mock timeout: %w", modeladapter.ErrModelTimeout)
			}
		}
		return workflow.FixedAgent(ctx, input)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PublishWorkflow(ctx, generatedPlanWorkflow(t)); err != nil {
		t.Fatal(err)
	}
	state, err := service.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := service.Advance(ctx, state.ID, state.Revision)
	if err != nil || first.Status != "paused" {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	second, err := service.Advance(ctx, first.ID, first.Revision)
	if err != nil || second.Status != "paused" {
		t.Fatalf("second=%+v err=%v", second, err)
	}
	failed, err := service.Advance(ctx, second.ID, second.Revision)
	if !errors.Is(err, modeladapter.ErrModelTimeout) || failed.Status != "failed" {
		t.Fatalf("third=%+v err=%v", failed, err)
	}
	rewound, err := service.Rewind(ctx, failed.ID, failed.Revision, second.CheckpointID)
	if err != nil || rewound.Status != "paused" {
		t.Fatalf("rewind=%+v err=%v", rewound, err)
	}
	failedAgain, err := service.Advance(ctx, rewound.ID, rewound.Revision)
	if !errors.Is(err, modeladapter.ErrModelTimeout) || failedAgain.Status != "failed" {
		t.Fatalf("retry attempt=%+v err=%v", failedAgain, err)
	}
	recovered, err := service.Retry(ctx, failedAgain.ID, failedAgain.Revision, "")
	if err != nil {
		t.Fatal(err)
	}
	completed, err := service.Advance(ctx, recovered.ID, recovered.Revision)
	if err != nil || completed.Status != "completed" {
		t.Fatalf("completed=%+v err=%v", completed, err)
	}
	if splitCalls != 1 {
		t.Fatalf("split calls=%d; accepted plan was not reused", splitCalls)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidPlanRetryClearsDisplayedDiagnostic(t *testing.T) {
	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "state.db")
	service, err := OpenWithAgent(ctx, db, func(_ context.Context, input workflow.AgentInput) (string, error) {
		if input.Kind == workflow.KindSplit {
			return `{"steps":[]}`, nil
		}
		return "context", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if _, err := service.PublishWorkflow(ctx, generatedPlanWorkflow(t)); err != nil {
		t.Fatal(err)
	}
	state, err := service.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	failed, err := service.Advance(ctx, state.ID, state.Revision)
	if err == nil || failed.Status != "failed" || failed.Diagnostic == "" {
		t.Fatalf("invalid plan=%+v err=%v", failed, err)
	}
	retried, err := service.Retry(ctx, state.ID, failed.Revision, "")
	if err != nil {
		t.Fatal(err)
	}
	queried, err := service.Status(ctx, state.ID)
	if err != nil || queried.Diagnostic != "" || retried.Diagnostic != "" {
		t.Fatalf("diagnostic survived recovery: state=%+v err=%v", queried, err)
	}
}

func TestModelHTTPTimeoutPersistsFailureThenRetryReusesPlan(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		text := string(body)
		switch {
		case strings.Contains(text, "Node: plan"):
			writeMockModelMessage(w, "Planning complete.")
		case strings.Contains(text, "Node: split"):
			writeMockModelMessage(w, `{"steps":[{"id":"inspect","title":"Inspect"}]}`)
		default:
			if calls.Add(1) == 1 {
				<-r.Context().Done()
				return
			}
			writeMockModelMessage(w, "Reviewed.")
		}
	}))
	defer server.Close()
	db := filepath.Join(t.TempDir(), "state.db")
	service, err := Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	definition := workflow.Definition{SchemaVersion: workflow.GeneratedPlanSchemaVersion, Start: "plan", Model: &workflow.ModelConfig{Model: "mock", BaseURL: server.URL + "/v1", TimeoutMS: 1000}, Nodes: []workflow.Node{{ID: "plan", Kind: workflow.KindPlan, Prompt: "Plan the task."}, {ID: "split", Kind: workflow.KindSplit, Prompt: "Split the task."}, {ID: "review", Kind: workflow.KindAgent, Prompt: "Review the task."}, {ID: "step_end", Kind: workflow.KindStepEnd}, {ID: "finish", Kind: workflow.KindFinish}}, Edges: []workflow.Edge{{From: "plan", To: "split", When: workflow.WhenNext}, {From: "split", To: "review", When: workflow.WhenNext}, {From: "review", To: "step_end", When: workflow.WhenNext}, {From: "step_end", To: "review", When: workflow.WhenMoreSteps}, {From: "step_end", To: "finish", When: workflow.WhenDone}}}
	raw, _ := json.Marshal(definition)
	if _, err := service.PublishWorkflow(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	state, err := service.Create(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	failed, err := service.Advance(t.Context(), state.ID, state.Revision)
	if !errors.Is(err, modeladapter.ErrModelTimeout) || failed.Status != "failed" {
		t.Fatalf("timeout state=%+v err=%v", failed, err)
	}
	failure, err := service.Failure(t.Context(), state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(failure.Events) != 1 || failure.Events[0].NodeID != "review" || failure.Events[0].Step != 1 {
		t.Fatalf("timeout failure details=%+v", failure)
	}
	retry, err := service.Retry(t.Context(), state.ID, failed.Revision, "")
	if err != nil {
		t.Fatal(err)
	}
	complete, err := service.Advance(t.Context(), state.ID, retry.Revision)
	if err != nil || complete.Status != "completed" {
		t.Fatalf("retry result=%+v err=%v", complete, err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("review model calls=%d; expected one failed request and one retry", got)
	}
}

func TestSpecialistHTTPFailureIsPersistedForRecovery(t *testing.T) {
	var reviewCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		text := string(body)
		switch {
		case strings.Contains(text, "Node: plan"):
			writeMockModelMessage(w, "Planning complete.")
		case strings.Contains(text, "Node: split"):
			writeMockModelMessage(w, `{"steps":[{"id":"inspect","title":"Inspect"}]}`)
		case reviewCalls.Add(1) == 1:
			writeMockToolCall(w, "jig_review_specialist", `{"request":"review"}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "mock specialist unavailable")
		}
	}))
	defer server.Close()
	db := filepath.Join(t.TempDir(), "state.db")
	service, err := Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	definition := workflow.Definition{SchemaVersion: workflow.GeneratedPlanSchemaVersion, Start: "plan", Model: &workflow.ModelConfig{Model: "mock", BaseURL: server.URL + "/v1", TimeoutMS: 1000}, Nodes: []workflow.Node{{ID: "plan", Kind: workflow.KindPlan, Prompt: "Plan the task."}, {ID: "split", Kind: workflow.KindSplit, Prompt: "Split the task."}, {ID: "review", Kind: workflow.KindAgent, Prompt: "Review the task."}, {ID: "step_end", Kind: workflow.KindStepEnd}, {ID: "finish", Kind: workflow.KindFinish}}, Edges: []workflow.Edge{{From: "plan", To: "split", When: workflow.WhenNext}, {From: "split", To: "review", When: workflow.WhenNext}, {From: "review", To: "step_end", When: workflow.WhenNext}, {From: "step_end", To: "review", When: workflow.WhenMoreSteps}, {From: "step_end", To: "finish", When: workflow.WhenDone}}}
	raw, _ := json.Marshal(definition)
	if _, err := service.PublishWorkflow(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	state, err := service.Create(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	failed, err := service.Advance(t.Context(), state.ID, state.Revision)
	if !errors.Is(err, modeladapter.ErrSpecialist) || failed.Status != "failed" {
		t.Fatalf("specialist state=%+v err=%v", failed, err)
	}
	failure, err := service.Failure(t.Context(), state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(failure.Events) != 1 || failure.Events[0].NodeID != "review" || !strings.Contains(string(failure.Events[0].Data), "specialist_failed") {
		t.Fatalf("specialist diagnostic=%+v", failure)
	}
	if _, err := service.Retry(t.Context(), state.ID, failed.Revision, ""); err != nil {
		t.Fatal(err)
	}
}

func writeMockModelMessage(w http.ResponseWriter, content string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"id": "mock", "object": "chat.completion", "created": 1, "model": "mock", "choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop"}}})
}
func writeMockToolCall(w http.ResponseWriter, name, args string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"id": "mock", "object": "chat.completion", "created": 1, "model": "mock", "choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": name, "arguments": args}}}}, "finish_reason": "tool_calls"}}})
}

func TestAcceptedPlanSurvivesProcessRestartBeforeCheckpoint(t *testing.T) {
	ctx := context.Background()
	db, workDir := filepath.Join(t.TempDir(), "state.db"), t.TempDir()
	first, err := OpenWithAgent(ctx, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.PublishWorkflow(ctx, generatedPlanWorkflow(t)); err != nil {
		t.Fatal(err)
	}
	state, err := first.Create(ctx, workDir)
	if err != nil {
		t.Fatal(err)
	}
	interrupted := errors.New("phase interrupted")
	planCalls := 0
	first.agent = func(_ context.Context, input workflow.AgentInput) (string, error) {
		if input.Kind == workflow.KindSplit {
			planCalls++
			return `{"steps":[{"id":"original","title":"Original"}]}`, nil
		}
		if input.Kind == workflow.KindAgent {
			return "", interrupted
		}
		return "planning context", nil
	}
	if _, err := first.Advance(ctx, state.ID, state.Revision); !errors.Is(err, interrupted) {
		t.Fatalf("first advance error = %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second, err := OpenWithAgent(ctx, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	var resumed workflow.AgentInput
	second.agent = func(_ context.Context, input workflow.AgentInput) (string, error) {
		if input.Kind == workflow.KindSplit {
			planCalls++
			return `{"steps":[{"id":"changed","title":"Changed"}]}`, nil
		}
		if input.Kind == workflow.KindAgent {
			resumed = input
		}
		return "ok", nil
	}
	advanced, err := second.Advance(ctx, state.ID, state.Revision)
	if err != nil || advanced.Status != "completed" {
		t.Fatalf("resume = %+v, %v", advanced, err)
	}
	if planCalls != 1 {
		t.Fatalf("split calls after restart = %d, want 1", planCalls)
	}
	if resumed.StepID != "original" || len(resumed.Plan) != 1 || resumed.Messages[0] != "planning context" || resumed.Messages[1] != `{"steps":[{"id":"original","title":"Original"}]}` {
		t.Fatalf("resumed input did not use persisted planning context/plan: %+v", resumed)
	}
}

func TestInvalidGeneratedPlanIsPersistedBeforeAnyStep(t *testing.T) {
	ctx := context.Background()
	db, workDir := filepath.Join(t.TempDir(), "state.db"), t.TempDir()
	service, err := OpenWithAgent(ctx, db, func(_ context.Context, input workflow.AgentInput) (string, error) {
		if input.Kind == workflow.KindSplit {
			return `{"steps":[{"id":"same","title":"one"},{"id":"same","title":"two"}]}`, nil
		}
		return "context", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if _, err := service.PublishWorkflow(ctx, generatedPlanWorkflow(t)); err != nil {
		t.Fatal(err)
	}
	state, err := service.Create(ctx, workDir)
	if err != nil {
		t.Fatal(err)
	}
	failed, err := service.Advance(ctx, state.ID, state.Revision)
	if err == nil || failed.Status != "failed" {
		t.Fatalf("invalid plan result = %+v, %v", failed, err)
	}
	if !strings.Contains(failed.Diagnostic, "duplicated") {
		t.Fatalf("status diagnostic = %q", failed.Diagnostic)
	}
	queried, err := service.Status(ctx, state.ID)
	if err != nil || queried.Diagnostic != failed.Diagnostic {
		t.Fatalf("persisted status diagnostic = %q, %v", queried.Diagnostic, err)
	}
	_, events, err := service.ReadEvents(ctx, state.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range events {
		if event.Type == "invalid_plan" {
			found = true
		}
	}
	if !found {
		t.Fatalf("events do not contain invalid_plan: %+v", events)
	}
}

func generatedPlanWorkflow(t *testing.T) []byte {
	t.Helper()
	definition := workflow.Definition{
		SchemaVersion: workflow.GeneratedPlanSchemaVersion, Start: "plan",
		Nodes: []workflow.Node{{ID: "plan", Kind: workflow.KindPlan, Prompt: "Plan."}, {ID: "split", Kind: workflow.KindSplit, Prompt: "Split."}, {ID: "review", Kind: workflow.KindAgent, Prompt: "Review."}, {ID: "step_end", Kind: workflow.KindStepEnd}, {ID: "finish", Kind: workflow.KindFinish}},
		Edges: []workflow.Edge{{From: "plan", To: "split", When: workflow.WhenNext}, {From: "split", To: "review", When: workflow.WhenNext}, {From: "review", To: "step_end", When: workflow.WhenNext}, {From: "step_end", To: "review", When: workflow.WhenMoreSteps}, {From: "step_end", To: "finish", When: workflow.WhenDone}},
	}
	data, err := json.Marshal(definition)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCommandAppliesConfiguredTimeout(t *testing.T) {
	t.Setenv("JIG_COMMAND_HELPER", "sleep")
	t.Setenv("JIG_COMMAND_DELAY_MS", "3000")
	result := executeCommand(t.Context(), t.TempDir(), commandHelperNode(50))
	if result.ExitCode != -1 || result.Error != context.DeadlineExceeded.Error() {
		t.Fatalf("expected a timed-out command result, got %+v", result)
	}
}

func TestCommandPreservesExitOutputAndStartErrors(t *testing.T) {
	t.Setenv("JIG_COMMAND_HELPER", "exit")
	t.Setenv("JIG_COMMAND_EXIT", "7")
	result := executeCommand(t.Context(), t.TempDir(), commandHelperNode(5000))
	if result.ExitCode != 7 || result.Stdout != "helper output" || result.Error != "" {
		t.Fatalf("nonzero command result = %+v", result)
	}
	result = executeCommand(t.Context(), t.TempDir(), workflow.Node{
		Argv: []string{filepath.Join(t.TempDir(), "missing-executable")}, TimeoutMS: 5000,
	})
	if result.ExitCode != -1 || result.Error == "" {
		t.Fatalf("missing executable result = %+v", result)
	}
}

func TestCommandTruncatesBothOutputStreams(t *testing.T) {
	t.Setenv("JIG_COMMAND_HELPER", "large")
	result := executeCommand(t.Context(), t.TempDir(), commandHelperNode(5000))
	if result.ExitCode != 0 || result.Error != "" || len(result.Stdout) != commandOutputLimit || len(result.Stderr) != commandOutputLimit || !result.StdoutTruncated || !result.StderrTruncated {
		t.Fatalf("large command output = %+v", result)
	}
}

func TestCommandDoesNotLaunchWhenAlreadyCanceled(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "should-not-start")
	t.Setenv("JIG_COMMAND_HELPER", "mark")
	t.Setenv("JIG_COMMAND_READY", ready)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result := executeCommand(ctx, t.TempDir(), commandHelperNode(5000))
	if result.ExitCode != -1 || result.Error != context.Canceled.Error() {
		t.Fatalf("result = %+v", result)
	}
	if _, err := os.Stat(ready); !os.IsNotExist(err) {
		t.Fatalf("command was launched after cancellation: %v", err)
	}
}

func TestCommandCancellationKillsDescendants(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "descendant-ran")
	ready := filepath.Join(t.TempDir(), "descendant-ready")
	release := filepath.Join(t.TempDir(), "descendant-release")
	t.Setenv("JIG_COMMAND_HELPER", "child")
	t.Setenv("JIG_COMMAND_MARKER", marker)
	t.Setenv("JIG_COMMAND_READY", ready)
	t.Setenv("JIG_COMMAND_RELEASE", release)
	t.Setenv("JIG_COMMAND_DELAY_MS", "1500")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan workflow.CommandResult, 1)
	go func() { done <- executeCommand(ctx, t.TempDir(), commandHelperNode(5000)) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("descendant did not start before cancellation")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	result := <-done
	if result.ExitCode != -1 || result.Error != context.Canceled.Error() {
		t.Fatalf("result = %+v", result)
	}
	if err := os.WriteFile(release, []byte("release"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("descendant survived cancellation: stat error=%v", err)
	}
}

func TestCommandCleansDescendantsAfterParentExit(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "descendant-ran")
	ready := filepath.Join(t.TempDir(), "descendant-ready")
	release := filepath.Join(t.TempDir(), "descendant-release")
	t.Setenv("JIG_COMMAND_HELPER", "orphan")
	t.Setenv("JIG_COMMAND_MARKER", marker)
	t.Setenv("JIG_COMMAND_READY", ready)
	t.Setenv("JIG_COMMAND_RELEASE", release)
	result := executeCommand(t.Context(), t.TempDir(), commandHelperNode(5000))
	if result.ExitCode != 0 || result.Error != "" {
		t.Fatalf("parent exit result = %+v", result)
	}
	if result.StdoutTruncated || result.StderrTruncated {
		t.Fatalf("cleaned descendants should not truncate output: %+v", result)
	}
	if _, err := os.Stat(ready); err != nil {
		t.Fatalf("descendant did not report ready: %v", err)
	}
	if err := os.WriteFile(release, []byte("release"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("descendant survived command cleanup: stat error=%v", err)
	}
}

func TestCommandProcessHelper(t *testing.T) {
	mode := os.Getenv("JIG_COMMAND_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "sleep":
		time.Sleep(time.Duration(mustEnvInt("JIG_COMMAND_DELAY_MS")) * time.Millisecond)
	case "exit":
		fmt.Fprint(os.Stdout, "helper output")
		os.Exit(mustEnvInt("JIG_COMMAND_EXIT"))
	case "large":
		fmt.Fprint(os.Stdout, strings.Repeat("x", commandOutputLimit+1))
		fmt.Fprint(os.Stderr, strings.Repeat("y", commandOutputLimit+1))
		os.Exit(0)
	case "append":
		f, err := os.OpenFile("checks.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(90)
		}
		_, writeErr := fmt.Fprintln(f, "verified")
		if err := errors.Join(writeErr, f.Close()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(90)
		}
		os.Exit(0)
	case "child":
		child := exec.Command(os.Args[0], "-test.run=TestCommandProcessHelper")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		child.Env = append(os.Environ(), "JIG_COMMAND_HELPER=mark", "JIG_COMMAND_MARKER="+os.Getenv("JIG_COMMAND_MARKER"), "JIG_COMMAND_READY="+os.Getenv("JIG_COMMAND_READY"), "JIG_COMMAND_RELEASE="+os.Getenv("JIG_COMMAND_RELEASE"))
		if err := child.Start(); err != nil {
			os.Exit(90)
		}
		for {
			if _, err := os.Stat(os.Getenv("JIG_COMMAND_READY")); err == nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		time.Sleep(10 * time.Second)
		os.Exit(0)
	case "orphan":
		child := exec.Command(os.Args[0], "-test.run=TestCommandProcessHelper")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		child.Env = append(os.Environ(), "JIG_COMMAND_HELPER=mark", "JIG_COMMAND_MARKER="+os.Getenv("JIG_COMMAND_MARKER"), "JIG_COMMAND_READY="+os.Getenv("JIG_COMMAND_READY"), "JIG_COMMAND_RELEASE="+os.Getenv("JIG_COMMAND_RELEASE"))
		if err := child.Start(); err != nil {
			os.Exit(90)
		}
		for {
			if _, err := os.Stat(os.Getenv("JIG_COMMAND_READY")); err == nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		os.Exit(0)
	case "mark":
		_ = os.WriteFile(os.Getenv("JIG_COMMAND_READY"), []byte("ready"), 0600)
		for {
			if _, err := os.Stat(os.Getenv("JIG_COMMAND_RELEASE")); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = os.WriteFile(os.Getenv("JIG_COMMAND_MARKER"), []byte("alive"), 0600)
		os.Exit(0)
	}
	time.Sleep(10 * time.Second)
	_ = os.WriteFile(os.Getenv("JIG_COMMAND_MARKER"), []byte("alive"), 0600)
	os.Exit(0)
}

func commandHelperNode(timeoutMS int) workflow.Node {
	exe, _ := os.Executable()
	return workflow.Node{Argv: []string{exe, "-test.run=TestCommandProcessHelper"}, TimeoutMS: timeoutMS}
}

func mustEnvInt(name string) int {
	value, _ := strconv.Atoi(os.Getenv(name))
	return value
}
