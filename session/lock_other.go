//go:build !linux

package session

import "fmt"

type sessionFile struct{}

func lockSession(string) (*sessionFile, error) {
	return nil, fmt.Errorf("per-session OS locking requires Linux: %w", ErrInvalid)
}

func validateDatabaseIdentity(string) error { return nil }

func (*sessionFile) Close() error { return nil }
