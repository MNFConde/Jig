package core

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"jig/command"
	"jig/session"
	"jig/workflow"
)

func runAction(ctx context.Context, attempt *session.Advance, node workflow.Node, step int) (workflow.CommandResult, error) {
	return runActionWithExecutor(ctx, attempt, node, step, func(ctx context.Context, workDir string, node workflow.Node) (workflow.CommandResult, error) {
		return command.Execute(ctx, command.Spec{Argv: node.Argv, WorkDir: workDir, TimeoutMS: node.TimeoutMS})
	})
}

func runActionWithExecutor(ctx context.Context, attempt *session.Advance, node workflow.Node, step int, execute func(context.Context, string, workflow.Node) (workflow.CommandResult, error)) (workflow.CommandResult, error) {
	key := fmt.Sprintf("%d:%s", step, node.ID)
	stored, launch, err := attempt.Action(ctx, key)
	if err != nil {
		return workflow.CommandResult{ExitCode: -1}, fmt.Errorf("step %d action %s: %w", step, node.ID, err)
	}
	if !launch {
		var result workflow.CommandResult
		if err := json.Unmarshal(stored, &result); err != nil {
			return result, fmt.Errorf("decode stored command result: %w", err)
		}
		return result, nil
	}
	result, uncertain := execute(ctx, attempt.Session.WorkDir, node)
	if uncertain != nil {
		// Keep the durable intent unresolved when we cannot prove that the
		// command and its managed descendants have stopped.
		return result, fmt.Errorf("%w: command outcome is unknown: %v", session.ErrPending, uncertain)
	}
	payload, err := json.Marshal(result)
	if err != nil {
		return result, fmt.Errorf("encode command result: %w", err)
	}
	// Preserve a known result even if the caller canceled the graph invocation.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := attempt.SaveAction(saveCtx, key, payload); err != nil {
		return result, fmt.Errorf("persist command result: %w", err)
	}
	return result, nil
}
