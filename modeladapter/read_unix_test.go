//go:build !windows

package modeladapter

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/tool"
)

func TestReadToolRejectsFIFOWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	baseTool, err := readFileTool(dir)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := baseTool.(tool.InvokableTool).InvokableRun(context.Background(), `{"path":"pipe"}`)
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, ErrReadTool) {
			t.Fatalf("FIFO was accepted: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("reading a FIFO blocked")
	}
}

func TestReadToolAllowsSymlinkResolvedInsideWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sources"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sources", "notes.txt"), []byte("inside content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("sources", "notes.txt"), filepath.Join(dir, "notes-link.txt")); err != nil {
		t.Skipf("creating symlink is unavailable: %v", err)
	}
	baseTool, err := readFileTool(dir)
	if err != nil {
		t.Fatal(err)
	}
	output, err := baseTool.(tool.InvokableTool).InvokableRun(context.Background(), `{"path":"notes-link.txt"}`)
	if err != nil {
		t.Fatalf("read contained symlink: %v", err)
	}
	var result readOutput
	if err := json.Unmarshal([]byte(output), &result); err != nil || result.Content != "inside content" {
		t.Fatalf("symlink read = %q, error=%v", output, err)
	}
}
