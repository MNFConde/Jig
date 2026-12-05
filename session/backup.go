package session

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// BackupDatabase makes a consistent SQLite snapshot without modifying the source.
// Callers must stop all Jig processes using the source before migration.
func BackupDatabase(ctx context.Context, source, destination string) error {
	source, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	destination, err = filepath.Abs(destination)
	if err != nil {
		return err
	}
	info, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("inspect source %q: %w", source, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("source %q is not a regular file", source)
	}
	if _, err := os.Lstat(destination); err == nil {
		return fmt.Errorf("destination %q already exists", destination)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect destination %q: %w", destination, err)
	}
	f, err := os.CreateTemp(filepath.Dir(destination), ".jig-backup-*.db")
	if err != nil {
		return fmt.Errorf("create temporary backup: %w", err)
	}
	tmp := f.Name()
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Remove(tmp); err != nil {
		return err
	}
	defer os.Remove(tmp)
	p := filepath.ToSlash(source)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		return fmt.Errorf("backup SQLite database %q: %w", source, err)
	}
	// Link atomically refuses an existing destination, including a concurrent creator.
	if err := os.Link(tmp, destination); err != nil {
		return fmt.Errorf("publish backup %q without overwriting: %w", destination, err)
	}
	return nil
}
