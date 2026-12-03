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

func executeCommand(ctx context.Context, workDir string, node workflow.Node) (result workflow.CommandResult) {
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(node.TimeoutMS)*time.Millisecond)
	defer cancel()
	if err := runCtx.Err(); err != nil {
		return workflow.CommandResult{ExitCode: -1, Error: err.Error()}
	}
	var stdout, stderr commandOutput
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return workflow.CommandResult{ExitCode: -1, Error: fmt.Sprintf("create command job: %v", err)}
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
			closeFailure := fmt.Errorf("close command job: %w", closeErr)
			if result.Error != "" {
				closeFailure = errors.Join(errors.New(result.Error), closeFailure)
			}
			result.Error = closeFailure.Error()
		}
	}()
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return workflow.CommandResult{ExitCode: -1, Error: fmt.Sprintf("configure command job: %v", err)}
	}
	// Do not use CommandContext: its watcher may cancel between Start and Job
	// assignment, leaving a suspended process that could later be resumed alive.
	cmd := exec.Command(node.Argv[0], node.Argv[1:]...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = workDir, &stdout, &stderr
	cmd.SysProcAttr = &windows.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return workflow.CommandResult{ExitCode: -1, Error: err.Error()}
	}
	stopCommand := func() error {
		var cleanupErr error
		if terminateErr := windows.TerminateJobObject(job, 1); terminateErr != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("terminate command job: %w", terminateErr))
		}
		if closeErr := closeJob(); closeErr != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close command job: %w", closeErr))
		}
		if killErr := cmd.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) && !errors.Is(killErr, windows.ERROR_ACCESS_DENIED) {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("kill command process: %w", killErr))
		}
		return cleanupErr
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		cleanupErr := stopCommand()
		_, waitErr := waitCommandBounded(cmd)
		return workflow.CommandResult{ExitCode: -1, Error: errors.Join(fmt.Errorf("open isolated command process: %w", err), cleanupErr, waitErr).Error()}
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		cleanupErr := stopCommand()
		_, waitErr := waitCommandBounded(cmd)
		return workflow.CommandResult{ExitCode: -1, Error: errors.Join(fmt.Errorf("isolate command process: %w", err), cleanupErr, waitErr).Error()}
	}
	if runCtx.Err() != nil {
		cleanupErr := stopCommand()
		_, waitErr := waitCommandBounded(cmd)
		return workflow.CommandResult{ExitCode: -1, Error: errors.Join(runCtx.Err(), cleanupErr, waitErr).Error()}
	}
	if err := resumeCommandThread(uint32(cmd.Process.Pid)); err != nil {
		cleanupErr := stopCommand()
		_, waitErr := waitCommandBounded(cmd)
		return workflow.CommandResult{ExitCode: -1, Error: errors.Join(fmt.Errorf("start isolated command: %w", err), cleanupErr, waitErr).Error()}
	}
	if runCtx.Err() != nil {
		cleanupErr := stopCommand()
		_, waitErr := waitCommandBounded(cmd)
		return workflow.CommandResult{ExitCode: -1, Error: errors.Join(runCtx.Err(), cleanupErr, waitErr).Error()}
	} else {
		wait := make(chan error, 1)
		go func() { wait <- cmd.Wait() }()
		select {
		case err = <-wait:
		case <-runCtx.Done():
			cleanupErr := stopCommand()
			var waitErr error
			select {
			case err = <-wait:
			case <-time.After(2 * time.Second):
				waitErr = errors.New("timed out waiting for command termination")
			}
			if cleanupErr != nil {
				return workflow.CommandResult{ExitCode: -1, Error: errors.Join(runCtx.Err(), cleanupErr, waitErr).Error()}
			}
			if waitErr != nil {
				return workflow.CommandResult{ExitCode: -1, Error: errors.Join(runCtx.Err(), waitErr).Error()}
			}
		}
	}
	result = workflow.CommandResult{Stdout: stdout.buffer.String(), Stderr: stderr.buffer.String(), StdoutTruncated: stdout.truncated, StderrTruncated: stderr.truncated}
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
