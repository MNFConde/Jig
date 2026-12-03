//go:build linux || darwin

package jig

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"jig/workflow"
)

func executeCommand(ctx context.Context, workDir string, node workflow.Node) workflow.CommandResult {
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(node.TimeoutMS)*time.Millisecond)
	defer cancel()
	var stdout, stderr commandOutput
	cmd := exec.CommandContext(runCtx, node.Argv[0], node.Argv[1:]...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = workDir, &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	result := workflow.CommandResult{Stdout: stdout.buffer.String(), Stderr: stderr.buffer.String(), StdoutTruncated: stdout.truncated, StderrTruncated: stderr.truncated}
	// If the command exited before a descendant that inherited its pipes, WaitDelay
	// lets Run return while the process group still exists. Close the group now.
	if cmd.Process != nil {
		if killErr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
			result.ExitCode, result.Error = -1, "clean up command process group: "+killErr.Error()
			return result
		}
	}
	if err == nil {
		return result
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		result.ExitCode = 0
		result.StdoutTruncated, result.StderrTruncated = true, true
		return result
	}
	if runCtx.Err() != nil {
		result.ExitCode, result.Error = -1, runCtx.Err().Error()
		return result
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() >= 0 {
		result.ExitCode = exitErr.ExitCode()
		return result
	}
	result.ExitCode, result.Error = -1, err.Error()
	return result
}
