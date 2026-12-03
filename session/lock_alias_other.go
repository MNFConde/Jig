//go:build !linux && !windows && !darwin

package session

func canonicalDatabaseAlias(path string) (string, error) { return path, nil }
