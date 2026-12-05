//go:build darwin

package command

import (
	"errors"
	"fmt"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func killCommandGroup(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if !errors.Is(err, syscall.EPERM) {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	deadline := time.Now().Add(time.Second)
	return resolveDarwinGroupSignal(pid, err, func(pid int) ([]unix.KinfoProc, error) {
		return unix.SysctlKinfoProcSlice("kern.proc.pgrp", pid)
	}, func() bool {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		time.Sleep(min(5*time.Millisecond, remaining))
		return true
	})
}

// XNU may return EPERM for a process group containing only zombies. The leader
// remains unreaped until after this check, so require it to appear in the
// inventory and accept EPERM only when every listed member is a zombie.
func resolveDarwinGroupSignal(pid int, signalErr error, list func(int) ([]unix.KinfoProc, error), retry func() bool) error {
	if signalErr == nil || errors.Is(signalErr, syscall.ESRCH) {
		return nil
	}
	if !errors.Is(signalErr, syscall.EPERM) {
		return signalErr
	}
	const zombieState = 5 // SZOMB in Darwin <sys/proc.h>.
	for {
		processes, err := list(pid)
		if err != nil {
			return errors.Join(signalErr, fmt.Errorf("inspect command process group: %w", err))
		}
		leaderFound := false
		var live []string
		liveCount := 0
		for _, process := range processes {
			if int(process.Proc.P_pid) == pid {
				leaderFound = true
			}
			if process.Proc.P_stat != zombieState {
				liveCount++
				if len(live) < 8 {
					live = append(live, fmt.Sprintf("%d:%d", process.Proc.P_pid, process.Proc.P_stat))
				}
			}
		}
		if !leaderFound {
			return fmt.Errorf("%w: command group leader %d missing from process inventory", signalErr, pid)
		}
		if liveCount == 0 {
			return nil
		}
		if !retry() {
			return fmt.Errorf("%w: command group %d has %d live members (sample pid:state %v)", signalErr, pid, liveCount, live)
		}
	}
}
