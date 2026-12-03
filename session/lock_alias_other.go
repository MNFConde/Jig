//go:build !linux && !windows && !darwin

package session

import "path/filepath"

func canonicalDatabaseAlias(path string) (string, error) { return filepath.EvalSymlinks(path) }
