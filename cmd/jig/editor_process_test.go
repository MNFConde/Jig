package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type editorLineResult struct {
	line string
	err  error
}

func TestEditorReadyURLIsPrintedAfterListenerStarts(t *testing.T) {
	dir := t.TempDir()
	assets := filepath.Join(dir, "assets")
	if err := os.Mkdir(assets, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "index.html"), []byte("editor ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"--db", filepath.Join(dir, "state.db"), "editor", "--listen", "127.0.0.1:0", "--assets", assets, "--no-browser", "--ready-url"}, writer, io.Discard)
		_ = writer.Close()
	}()
	lines := make(chan editorLineResult, 1)
	go func() {
		buffered := bufio.NewReader(reader)
		for {
			line, err := buffered.ReadString('\n')
			lines <- editorLineResult{line: line, err: err}
			if err != nil {
				return
			}
		}
	}()
	var ready editorLineResult
	select {
	case ready = <-lines:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("editor did not publish its startup URL")
	}
	if ready.err != nil || !strings.HasPrefix(ready.line, "JIG_EDITOR_URL=http://127.0.0.1:") {
		cancel()
		t.Fatalf("ready line = %q, err = %v", ready.line, ready.err)
	}
	address := strings.TrimSpace(strings.TrimPrefix(ready.line, "JIG_EDITOR_URL="))
	response, err := http.Get(address)
	if err != nil {
		cancel()
		t.Fatalf("editor URL was not listening when published: %v", err)
	}
	body, readErr := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if readErr != nil || response.StatusCode != http.StatusOK || string(body) != "editor ready" {
		cancel()
		t.Fatalf("editor response status=%s body=%q err=%v", response.Status, body, readErr)
	}

	cancel()
	select {
	case final := <-lines:
		if final.err != nil || !strings.Contains(final.line, `"status":"stopped"`) {
			t.Fatalf("final editor response = %q, err = %v", final.line, final.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("editor did not shut down after cancellation")
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("editor command exited with code %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("editor command did not return after cancellation")
	}
}
