//go:build linux || darwin

package host

import (
	"fmt"
	"os"
	"syscall"
)

func identity(dir string) (string, error) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", errBinding
	}
	stat := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%s:%d:%d", dir, stat.Dev, stat.Ino), nil
}

func lockState(dir string) (*os.File, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, errBinding
	}
	info, err := f.Stat()
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errBinding
	}
	return f, nil
}
