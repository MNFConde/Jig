package jig

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jig/workflow"
)

func TestResumeReusesDurableCommandResult(t *testing.T) {
	ctx := t.Context()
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
	result := executeCommand(t.Context(), t.TempDir(), workflow.Node{
		Argv: []string{"sh", "-c", "sleep 3"}, TimeoutMS: 50,
	})
	if result.ExitCode != -1 || result.Error != context.DeadlineExceeded.Error() {
		t.Fatalf("expected a timed-out command result, got %+v", result)
	}
}
