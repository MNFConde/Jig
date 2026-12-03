//go:build linux

package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Linux keeps the established real-path sidecar location by resolving links
// through the platform hook before the lock directory is derived.
func canonicalDatabaseAlias(path string) (string, error) { return filepath.EvalSymlinks(path) }

type sessionFile struct {
	file *os.File
}

func lockSession(path string) (*sessionFile, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open session lock file: %w", err)
	}
	syscall.CloseOnExec(int(file.Fd()))
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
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
	if !ok {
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
	unlockErr := syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	closeErr := file.Close()
	return errors.Join(unlockErr, closeErr)
}
