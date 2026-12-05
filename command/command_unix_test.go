//go:build linux || darwin

package command

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"testing"
)

func TestCommandCleansGroupBeforeReapingLeader(t *testing.T) {
	t.Setenv("JIG_COMMAND_HELPER", "exit")
	t.Setenv("JIG_COMMAND_EXIT", "0")
	checked := false
	result, err := executeUnixCommand(t.Context(), commandHelperSpec(t, t.TempDir(), 5000), commandLeaderExited, func(pid int) error {
		exited, err := commandLeaderExited(pid)
		if err != nil || !exited {
			return fmt.Errorf("leader not waitable during cleanup: exited=%v err=%v", exited, err)
		}
		if err := syscall.Kill(pid, 0); err != nil {
			return fmt.Errorf("leader was already reaped: %w", err)
		}
		checked = true
		return killCommandGroup(pid)
	})
	if err != nil || result.ExitCode != 0 || !checked {
		t.Fatalf("command = %+v, cleanup checked=%v, error=%v", result, checked, err)
	}
}

func TestCommandObservationFailureDoesNotSignalGroup(t *testing.T) {
	t.Setenv("JIG_COMMAND_HELPER", "exit")
	t.Setenv("JIG_COMMAND_EXIT", "0")
	want := errors.New("exit observation failed")
	signaled := false
	result, err := executeUnixCommand(context.Background(), commandHelperSpec(t, t.TempDir(), 5000), func(int) (bool, error) {
		return false, want
	}, func(int) error {
		signaled = true
		return nil
	})
	if !errors.Is(err, want) || result.ExitCode != -1 || signaled {
		t.Fatalf("command = %+v, signaled=%v, error=%v", result, signaled, err)
	}
}

func TestCommandCleanupFailureIsUnknown(t *testing.T) {
	t.Setenv("JIG_COMMAND_HELPER", "exit")
	t.Setenv("JIG_COMMAND_EXIT", "0")
	want := errors.New("group cleanup failed")
	result, err := executeUnixCommand(t.Context(), commandHelperSpec(t, t.TempDir(), 5000), commandLeaderExited, func(int) error {
		return want
	})
	if !errors.Is(err, want) || result.ExitCode != -1 {
		t.Fatalf("command = %+v, error=%v", result, err)
	}
}

func TestCommandWaitFailureIsUnknown(t *testing.T) {
	for _, tc := range []struct {
		name, helper string
		timeoutMS    int
		reapOnCall   int
	}{
		{name: "normal exit", helper: "exit", timeoutMS: 5000, reapOnCall: 1},
		{name: "cancellation", helper: "sleep", timeoutMS: 50, reapOnCall: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("JIG_COMMAND_HELPER", tc.helper)
			t.Setenv("JIG_COMMAND_EXIT", "0")
			t.Setenv("JIG_COMMAND_DELAY_MS", "3000")
			calls := 0
			reaped := false
			result, err := executeUnixCommand(t.Context(), commandHelperSpec(t, t.TempDir(), tc.timeoutMS), commandLeaderExited, func(pid int) error {
				calls++
				if err := killCommandGroup(pid); err != nil {
					return err
				}
				if calls == tc.reapOnCall {
					// Simulate another process-wide waiter consuming the exit status.
					var status syscall.WaitStatus
					_, err := syscall.Wait4(pid, &status, 0, nil)
					reaped = err == nil
					return err
				}
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), "wait for command leader") || result.ExitCode != -1 || calls != tc.reapOnCall || !reaped {
				t.Fatalf("command = %+v, cleanup calls=%d, reaped=%v, error=%v", result, calls, reaped, err)
			}
		})
	}
}
