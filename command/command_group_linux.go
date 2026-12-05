//go:build linux

package command

import (
	"errors"
	"syscall"
)

func killCommandGroup(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
