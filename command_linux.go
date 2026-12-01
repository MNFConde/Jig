package jig

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"jig/session"
	"jig/workflow"
)

const commandOutputLimit = 64 * 1024

func runAction(ctx context.Context, attempt *session.Advance, node workflow.Node, step int) (workflow.CommandResult, error) {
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
	result := executeCommand(ctx, attempt.Session.WorkDir, node)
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

func executeCommand(ctx context.Context, workDir string, node workflow.Node) workflow.CommandResult {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(node.TimeoutMS)*time.Millisecond)
	defer cancel()
	var stdout, stderr commandOutput
	cmd := exec.CommandContext(ctx, node.Argv[0], node.Argv[1:]...)
	cmd.Dir = workDir
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// Kill the command group so ordinary child processes cannot hold the pipes open.
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	result := workflow.CommandResult{
		Stdout: stdout.buffer.String(), Stderr: stderr.buffer.String(),
		StdoutTruncated: stdout.truncated, StderrTruncated: stderr.truncated,
	}
	if err == nil {
		return result
	}
	if ctx.Err() != nil {
		result.ExitCode = -1
		result.Error = ctx.Err().Error()
		return result
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() >= 0 {
		result.ExitCode = exitErr.ExitCode()
		return result
	}
	result.ExitCode = -1
	result.Error = err.Error()
	return result
}

type commandOutput struct {
	buffer    bytes.Buffer
	truncated bool
}

func (o *commandOutput) Write(data []byte) (int, error) {
	keep := min(len(data), commandOutputLimit-o.buffer.Len())
	o.truncated = o.truncated || keep < len(data)
	_, _ = o.buffer.Write(data[:keep])
	return len(data), nil
}
