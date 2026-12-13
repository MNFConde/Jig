//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercise the actual pipe, child cleanup and readiness handshake without
// launching a browser. Invalid publishers must never supply a usable handle.
func TestEditorChildHandshake(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "editor-stub")
	if _, err := startEditorSubprocess(t.Context(), child, ""); err == nil {
		t.Fatal("missing child accepted")
	}
	const script = `#!/bin/sh
test "$1" = "--db" && test "$3" = "editor" && test "$4" = "--no-browser" && test "$5" = "--ready-url" || exit 3
case "$2" in
  fail) echo "editor failed" >&2; exit 2 ;;
  hang) exec sleep 15 ;;
  ok) echo "JIG_EDITOR_URL=http://127.0.0.1:1234"; exec sleep 0.1 ;;
  *) echo "$2"; exec sleep 15 ;;
esac
`
	if err := os.WriteFile(child, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ response, want string }{
		{"fail", "editor failed"}, {"hang", "canceled"}, {"not ready", "invalid startup response"},
		{"JIG_EDITOR_URL=https://localhost:443", "invalid loopback"},
		{"JIG_EDITOR_URL=http://example.test", "non-loopback"},
		{"JIG_EDITOR_URL=http://192.0.2.1", "non-loopback"},
	} {
		t.Run(test.response, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if test.response == "hang" {
				cancel()
			}
			handle, err := startEditorSubprocess(ctx, child, test.response)
			if err == nil || !strings.Contains(err.Error(), test.want) || handle.URL != "" {
				t.Fatalf("handle=%v err=%v", handle, err)
			}
		})
	}
	handle, err := startEditorSubprocess(t.Context(), child, "ok")
	if err != nil || handle.URL != "http://127.0.0.1:1234" {
		t.Fatalf("ready=%v err=%v", handle, err)
	}
	select {
	case err := <-handle.Done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("child exit was not reported")
	}
}
