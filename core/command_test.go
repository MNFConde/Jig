package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jig/session"
	"jig/workflow"
)

func TestCommandUnknownCleanupRequiresConfirmation(t *testing.T) {
	ctx := t.Context()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Publish(ctx, "v1", []byte("snapshot")); err != nil {
		t.Fatal(err)
	}
	state, err := store.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := store.Claim(ctx, state.ID, state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = attempt.Close() })
	_, err = runActionWithExecutor(ctx, attempt, workflow.Node{ID: "command"}, 1, func(context.Context, string, workflow.Node) (workflow.CommandResult, error) {
		return workflow.CommandResult{ExitCode: -1, Error: "cleanup failed"}, errors.New("cleanup failed")
	})
	if !errors.Is(err, session.ErrPending) {
		t.Fatalf("unconfirmed cleanup: got %v, want pending confirmation", err)
	}
	if _, _, err := attempt.Action(ctx, "1:command"); !errors.Is(err, session.ErrPending) {
		t.Fatalf("action result was saved or replayed: %v", err)
	}
}

func TestCommandFailureIsDurableAndStoppedCommandsAreNotRetryable(t *testing.T) {
	ctx := t.Context()
	t.Setenv("JIG_COMMAND_HELPER", "exit")
	service, err := OpenWithAgent(ctx, filepath.Join(t.TempDir(), "state.db"), workflow.FixedAgent)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	input, err := os.ReadFile("../examples/two-step.json")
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
	state, err := service.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	failed, err := service.Advance(ctx, state.ID, state.Revision)
	if !errors.Is(err, ErrExecutionFailed) || failed.Status != "failed" || failed.Revision != state.Revision+1 {
		t.Fatalf("failed advance state=%+v err=%v", failed, err)
	}
	failure, err := service.Failure(ctx, state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if failure.Status != "failed" || len(failure.Events) != 1 || failure.Events[0].Type != "failure_diagnostic" || !strings.Contains(string(failure.Events[0].Data), "command test for step step-1 exited with code 17") {
		t.Fatalf("durable command failure=%+v", failure)
	}
	if _, err := service.Retry(ctx, failed.ID, failed.Revision, "1:test"); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("stop-policy command retry error=%v, want a rejected recovery", err)
	}
}

func TestWorkflowClarificationReusesCompletedCommand(t *testing.T) {
	ctx := t.Context()
	t.Setenv("JIG_COMMAND_HELPER", "append")
	service, err := OpenWithAgent(ctx, filepath.Join(t.TempDir(), "state.db"), func(ctx context.Context, input workflow.AgentInput) (string, error) {
		if input.Kind == workflow.KindCommand && !strings.Contains(strings.Join(input.Messages, "\n"), "Use the test output") {
			return `{"jig_clarification":"How should I use the test output?"}`, nil
		}
		return workflow.FixedAgent(ctx, input)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	raw, err := os.ReadFile("../examples/two-step.json")
	if err != nil {
		t.Fatal(err)
	}
	var definition workflow.Definition
	if err := json.Unmarshal(raw, &definition); err != nil {
		t.Fatal(err)
	}
	for i := range definition.Nodes {
		if definition.Nodes[i].Kind == workflow.KindCommand {
			definition.Nodes[i].Argv = commandHelperNode(5000).Argv
		}
	}
	raw, _ = json.Marshal(definition)
	if _, err := service.PublishWorkflow(ctx, raw); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	state, err := service.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	wait, err := service.Advance(ctx, state.ID, state.Revision)
	if err != nil || wait.Clarification == nil || wait.CheckpointID != state.CheckpointID {
		t.Fatalf("wait = %+v / %v", wait, err)
	}
	reply, err := service.Input(ctx, wait.ID, wait.Revision, "Use the test output", "auto")
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := service.Advance(ctx, reply.Session.ID, reply.Session.Revision)
	if err != nil || resumed.Status != "paused" {
		t.Fatalf("resume = %+v / %v", resumed, err)
	}
	output, err := os.ReadFile(filepath.Join(dir, "checks.log"))
	if err != nil || string(output) != "verified\n" {
		t.Fatalf("command was missing or re-executed: %q / %v", output, err)
	}
}

func TestCommandFailureMessageUsesLatestCommandAndFallsBackSafely(t *testing.T) {
	for _, tc := range []struct {
		name   string
		events []workflow.Event
		want   string
	}{
		{name: "empty history", want: "configured command failed and stopped the workflow"},
		{name: "latest event is not a command", events: []workflow.Event{{Type: "failed"}}, want: "configured command failed and stopped the workflow"},
		{name: "malformed command result", events: []workflow.Event{{Type: "command", NodeID: "run", Data: json.RawMessage("{")}}, want: "configured command failed and stopped the workflow"},
		{name: "command result", events: []workflow.Event{{Type: "command", NodeID: "run", Data: json.RawMessage(`{"step_id":"inspect","result":{"exit_code":7}}`)}}, want: "command run for step inspect exited with code 7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := commandFailureMessage(tc.events); got != tc.want {
				t.Fatalf("commandFailureMessage() = %q, want %q", got, tc.want)
			}
		})
	}
}
