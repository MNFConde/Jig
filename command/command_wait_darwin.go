//go:build darwin

package command

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

func commandLeaderExited(pid int) (bool, error) {
	// Darwin's siginfo_t starts with these four int32 fields. The remaining
	// storage is larger than the kernel's 64-bit siginfo_t and is 8-byte aligned.
	var info struct {
		Signo int32
		Errno int32
		Code  int32
		PID   int32
		Rest  [14]uint64
	}
	// Darwin <sys/wait.h> defines P_PID as 1; x/sys exposes no waitid wrapper.
	_, _, err := unix.Syscall6(unix.SYS_WAITID, 1, uintptr(pid), uintptr(unsafe.Pointer(&info)), uintptr(unix.WEXITED|unix.WNOHANG|unix.WNOWAIT), 0, 0)
	runtime.KeepAlive(&info)
	if err == unix.EINTR {
		return false, nil
	}
	if err != 0 {
		return false, err
	}
	return info.PID != 0, nil
}
