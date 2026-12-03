//go:build windows

package session

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

type sessionFile struct {
	file *os.File
	lock windows.Overlapped
}

func canonicalDatabaseAlias(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	buf := make([]uint16, 32768)
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(file.Fd()), &buf[0], uint32(len(buf)), 0)
	if err != nil {
		return "", err
	}
	if n == 0 || int(n) >= len(buf) {
		return "", fmt.Errorf("resolve long database path: invalid result")
	}
	finalPath := windows.UTF16ToString(buf[:n])
	if len(finalPath) >= 8 && finalPath[:8] == `\\?\UNC\` {
		finalPath = `\\` + finalPath[8:]
	} else if len(finalPath) >= 4 && finalPath[:4] == `\\?\` {
		finalPath = finalPath[4:]
	}
	return finalPath, nil
}

func validateDatabaseIdentity(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("inspect SQLite database identity: %w", err)
	}
	defer file.Close()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info); err != nil {
		return fmt.Errorf("inspect SQLite database identity: %w", err)
	}
	if info.VolumeSerialNumber == 0 || (info.FileIndexHigh == 0 && info.FileIndexLow == 0) {
		return invalid("database file identity is unavailable")
	}
	if info.NumberOfLinks > 1 {
		return invalid("SQLite database must not have hard-link aliases")
	}
	return nil
}

func lockSession(path string) (*sessionFile, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open session lock file: %w", err)
	}
	locked := &sessionFile{file: file}
	err = windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &locked.lock)
	if err != nil {
		_ = file.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, ErrConflict
		}
		return nil, fmt.Errorf("acquire session OS lock: %w", err)
	}
	return locked, nil
}

func (f *sessionFile) Close() error {
	if f == nil || f.file == nil {
		return nil
	}
	file := f.file
	f.file = nil
	err := windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &f.lock)
	return errors.Join(err, file.Close())
}
