//go:build linux || darwin

package jig

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"testing"
)

func TestCommandCleansGroupBeforeReapingLeader(t *testing.T) {
	t.Setenv("JIG_COMMAND_HELPER", "exit")
	t.Setenv("JIG_COMMAND_EXIT", "0")
	checked := false
	result, err := executeUnixCommand(t.Context(), t.TempDir(), commandHelperNode(5000), commandLeaderExited, func(pid int) error {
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
	result, err := executeUnixCommand(context.Background(), t.TempDir(), commandHelperNode(5000), func(int) (bool, error) {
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
	result, err := executeUnixCommand(t.Context(), t.TempDir(), commandHelperNode(5000), commandLeaderExited, func(int) error {
		return want
	})
	if !errors.Is(err, want) || result.ExitCode != -1 {
		t.Fatalf("command = %+v, error=%v", result, err)
	}
}
