//go:build windows

package jig

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"jig/workflow"
)

func executeCommand(ctx context.Context, workDir string, node workflow.Node) workflow.CommandResult {
	result, _ := executeActionCommand(ctx, workDir, node)
	return result
}

func executeActionCommand(ctx context.Context, workDir string, node workflow.Node) (result workflow.CommandResult, actionErr error) {
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(node.TimeoutMS)*time.Millisecond)
	defer cancel()
	if err := runCtx.Err(); err != nil {
		return workflow.CommandResult{ExitCode: -1, Error: err.Error()}, nil
	}
	var stdout, stderr commandOutput
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return workflow.CommandResult{ExitCode: -1, Error: fmt.Sprintf("create command job: %v", err)}, nil
	}
	jobOpen := true
	closeJob := func() error {
		if !jobOpen {
			return nil
		}
		jobOpen = false
		return windows.CloseHandle(job)
	}
	defer func() {
		if closeErr := closeJob(); closeErr != nil {
			result.ExitCode = -1
			result.Error = appendCommandError(result.Error, fmt.Errorf("close command job: %w", closeErr))
		}
	}()
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return workflow.CommandResult{ExitCode: -1, Error: fmt.Sprintf("configure command job: %v", err)}, nil
	}
	// Do not use CommandContext: its watcher may cancel between Start and Job
	// assignment, leaving a suspended process that could later be resumed alive.
	cmd := exec.Command(node.Argv[0], node.Argv[1:]...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = workDir, &stdout, &stderr
	cmd.SysProcAttr = &windows.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return workflow.CommandResult{ExitCode: -1, Error: err.Error()}, nil
	}
	stopCommand := func() error {
		var cleanupErr error
		terminateErr := windows.TerminateJobObject(job, 1)
		if closeErr := closeJob(); closeErr != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close command job: %w", closeErr), terminateErr)
		}
		if killErr := cmd.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) && !errors.Is(killErr, windows.ERROR_ACCESS_DENIED) {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("kill command process: %w", killErr))
		}
		return cleanupErr
	}
	knownNeverRan := func(reason error) (workflow.CommandResult, error) {
		cleanupErr := stopCommand()
		_, waitErr := waitCommandBounded(cmd)
		result := workflow.CommandResult{ExitCode: -1, Error: appendCommandError(reason.Error(), errors.Join(cleanupErr, waitErr))}
		if cleanupErr != nil || waitErr != nil {
			return result, errors.Join(cleanupErr, waitErr)
		}
		return result, nil
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return knownNeverRan(fmt.Errorf("open isolated command process: %w", err))
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return knownNeverRan(fmt.Errorf("isolate command process: %w", err))
	}
	if runCtx.Err() != nil {
		return knownNeverRan(runCtx.Err())
	}
	if err := resumeCommandThread(uint32(cmd.Process.Pid)); err != nil {
		return knownNeverRan(fmt.Errorf("start isolated command: %w", err))
	}
	for {
		status, waitErr := windows.WaitForSingleObject(process, 5)
		if waitErr != nil || (status != windows.WAIT_OBJECT_0 && status != uint32(windows.WAIT_TIMEOUT)) {
			cleanupErr := stopCommand()
			_, boundedErr := waitCommandBounded(cmd)
			uncertain := errors.Join(fmt.Errorf("observe command process: status %d: %v", status, waitErr), cleanupErr, boundedErr)
			return workflow.CommandResult{ExitCode: -1, Error: uncertain.Error()}, uncertain
		}
		if status == windows.WAIT_OBJECT_0 {
			break
		}
		if runCtx.Err() != nil {
			cleanupErr := stopCommand()
			waitErr, boundedErr := waitCommandBounded(cmd)
			if cleanupErr != nil || boundedErr != nil {
				uncertain := errors.Join(cleanupErr, boundedErr)
				return workflow.CommandResult{ExitCode: -1, Error: appendCommandError(runCtx.Err().Error(), uncertain)}, uncertain
			}
			result = workflow.CommandResult{ExitCode: -1, Error: runCtx.Err().Error(), Stdout: stdout.buffer.String(), Stderr: stderr.buffer.String(), StdoutTruncated: stdout.truncated, StderrTruncated: stderr.truncated}
			if errors.Is(waitErr, exec.ErrWaitDelay) {
				result.StdoutTruncated, result.StderrTruncated = true, true
			}
			return result, nil
		}
	}
	// The root has exited; closing the job kills descendants before Wait waits
	// for their inherited pipes, preserving complete output when possible.
	if closeErr := closeJob(); closeErr != nil {
		terminateErr := windows.TerminateJobObject(job, 1)
		_, boundedErr := waitCommandBounded(cmd)
		uncertain := errors.Join(fmt.Errorf("close command job after exit: %w", closeErr), terminateErr, boundedErr)
		return workflow.CommandResult{ExitCode: -1, Error: uncertain.Error()}, uncertain
	}
	var boundedErr error
	err, boundedErr = waitCommandBounded(cmd)
	if boundedErr != nil {
		return workflow.CommandResult{ExitCode: -1, Error: boundedErr.Error()}, boundedErr
	}
	result = workflow.CommandResult{Stdout: stdout.buffer.String(), Stderr: stderr.buffer.String(), StdoutTruncated: stdout.truncated, StderrTruncated: stderr.truncated}
	if err == nil {
		return result, nil
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		result.ExitCode = 0
		result.StdoutTruncated, result.StderrTruncated = true, true
		return result, nil
	}
	if runCtx.Err() != nil {
		result.ExitCode, result.Error = -1, runCtx.Err().Error()
		return result, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() >= 0 {
		result.ExitCode = exitErr.ExitCode()
		return result, nil
	}
	result.ExitCode, result.Error = -1, err.Error()
	return result, err
}

func appendCommandError(original string, added error) string {
	if added == nil {
		return original
	}
	if original == "" {
		return added.Error()
	}
	return errors.Join(errors.New(original), added).Error()
}

func waitCommandBounded(cmd *exec.Cmd) (error, error) {
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	select {
	case err := <-wait:
		return err, nil
	case <-time.After(2 * time.Second):
		return nil, errors.New("timed out waiting for command termination")
	}
}

func resumeCommandThread(pid uint32) error {
	// The process starts suspended, so its first instruction cannot create a child
	// before the Job Object has been assigned.
	for range 20 {
		snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
		if err != nil {
			return err
		}
		entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
		found := false
		for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
			if entry.OwnerProcessID != pid {
				continue
			}
			thread, openErr := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
			if openErr != nil {
				continue
			}
			_, err = windows.ResumeThread(thread)
			_ = windows.CloseHandle(thread)
			found = err == nil
			break
		}
		_ = windows.CloseHandle(snapshot)
		if found {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return errors.New("could not find suspended command thread")
}
