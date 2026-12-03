//go:build linux || darwin

package jig

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"

	"jig/workflow"
)

func executeCommand(ctx context.Context, workDir string, node workflow.Node) workflow.CommandResult {
	result, _ := executeActionCommand(ctx, workDir, node)
	return result
}

func executeActionCommand(ctx context.Context, workDir string, node workflow.Node) (workflow.CommandResult, error) {
	return executeUnixCommand(ctx, workDir, node, commandLeaderExited, killCommandGroup)
}

// executeUnixCommand is the sole waiter and group signaler for its command.
// It observes the leader without reaping it, so its PID cannot be reused as
// another process group while Jig sends the final cleanup signal.
func executeUnixCommand(ctx context.Context, workDir string, node workflow.Node, observe func(int) (bool, error), killGroup func(int) error) (workflow.CommandResult, error) {
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(node.TimeoutMS)*time.Millisecond)
	defer cancel()
	if err := runCtx.Err(); err != nil {
		return workflow.CommandResult{ExitCode: -1, Error: err.Error()}, nil
	}
	var stdout, stderr commandOutput
	cmd := exec.Command(node.Argv[0], node.Argv[1:]...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = workDir, &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return workflow.CommandResult{ExitCode: -1, Error: err.Error()}, nil
	}

	// If the monitor fails, do not signal a potentially reused PID. Leave the
	// action unresolved and eventually reap it when the process exits.
	unresolved := func(err error) (workflow.CommandResult, error) {
		go func() { _ = cmd.Wait() }()
		return workflow.CommandResult{ExitCode: -1, Error: err.Error()}, err
	}
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	ctxDone := runCtx.Done()
	var canceled error
	var cleanupTimer *time.Timer
	var cleanupDeadline <-chan time.Time
	defer func() {
		if cleanupTimer != nil {
			cleanupTimer.Stop()
		}
	}()
	for {
		exited, err := observe(cmd.Process.Pid)
		if err != nil {
			return unresolved(fmt.Errorf("observe command exit: %w", err))
		}
		if exited {
			break
		}
		select {
		case <-ctxDone:
			canceled = runCtx.Err()
			ctxDone = nil
			if err := killGroup(cmd.Process.Pid); err != nil {
				return unresolved(fmt.Errorf("stop command process group: %w", err))
			}
			cleanupTimer = time.NewTimer(2 * time.Second)
			cleanupDeadline = cleanupTimer.C
		case <-cleanupDeadline:
			return unresolved(errors.New("timed out waiting for command termination"))
		case <-ticker.C:
		}
	}
	// The leader is still waitable here. Kill ordinary descendants before
	// cmd.Wait reaps it and makes its PID eligible for reuse.
	if err := killGroup(cmd.Process.Pid); err != nil {
		_ = cmd.Wait()
		uncertain := fmt.Errorf("clean up command process group: %w", err)
		return workflow.CommandResult{ExitCode: -1, Error: uncertain.Error()}, uncertain
	}
	err := cmd.Wait()
	result := workflow.CommandResult{Stdout: stdout.buffer.String(), Stderr: stderr.buffer.String(), StdoutTruncated: stdout.truncated, StderrTruncated: stderr.truncated}
	if cmd.ProcessState == nil {
		uncertain := errors.New("wait for command leader: process state unavailable")
		if err != nil {
			uncertain = fmt.Errorf("wait for command leader: %w", err)
		}
		result.ExitCode, result.Error = -1, uncertain.Error()
		return result, uncertain
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		result.StdoutTruncated, result.StderrTruncated = true, true
	}
	if canceled != nil {
		result.ExitCode, result.Error = -1, canceled.Error()
		return result, nil
	}
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return result, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() >= 0 {
		result.ExitCode = exitErr.ExitCode()
		return result, nil
	}
	result.ExitCode, result.Error = -1, err.Error()
	return result, nil
}
