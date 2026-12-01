package jig

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

func TestCommandAppliesConfiguredTimeout(t *testing.T) {
	result := executeCommand(t.Context(), t.TempDir(), workflow.Node{
		Argv: []string{"sh", "-c", "sleep 3"}, TimeoutMS: 50,
	})
	if result.ExitCode != -1 || result.Error != context.DeadlineExceeded.Error() {
		t.Fatalf("expected a timed-out command result, got %+v", result)
	}
}
