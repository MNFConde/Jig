//go:build !linux && !windows

package session

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

type sessionFile struct{ file *os.File }

func lockSession(path string) (*sessionFile, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open session lock file: %w", err)
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, ErrConflict
		}
		return nil, fmt.Errorf("acquire session OS lock: %w", err)
	}
	return &sessionFile{file: file}, nil
}

func validateDatabaseIdentity(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect SQLite database identity: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Ino == 0 {
		return invalid("database file identity is unavailable")
	}
	if stat.Nlink > 1 {
		return invalid("SQLite database must not have hard-link aliases")
	}
	return nil
}

func (f *sessionFile) Close() error {
	if f == nil || f.file == nil {
		return nil
	}
	file := f.file
	f.file = nil
	return errors.Join(unix.Flock(int(file.Fd()), unix.LOCK_UN), file.Close())
}
