package jig

import (
	"errors"
	"fmt"
	"syscall"

	"golang.org/x/sys/unix"
)

func killCommandGroup(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGKILL)
	return resolveDarwinGroupSignal(pid, err, func(pid int) ([]unix.KinfoProc, error) {
		return unix.SysctlKinfoProcSlice("kern.proc.pgrp", pid)
	})
}

// XNU may return EPERM for a process group containing only zombies. The leader
// remains unreaped until after this check, so require it to appear in the
// inventory and accept EPERM only when every listed member is a zombie.
func resolveDarwinGroupSignal(pid int, signalErr error, list func(int) ([]unix.KinfoProc, error)) error {
	if signalErr == nil || errors.Is(signalErr, syscall.ESRCH) {
		return nil
	}
	if !errors.Is(signalErr, syscall.EPERM) {
		return signalErr
	}
	processes, err := list(pid)
	if err != nil {
		return errors.Join(signalErr, fmt.Errorf("inspect command process group: %w", err))
	}
	const zombieState = 5 // SZOMB in Darwin <sys/proc.h>.
	leaderFound := false
	for _, process := range processes {
		if process.Proc.P_stat != zombieState {
			return signalErr
		}
		if int(process.Proc.P_pid) == pid {
			leaderFound = true
		}
	}
	if !leaderFound {
		return signalErr
	}
	return nil
}
