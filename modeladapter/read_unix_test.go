//go:build !windows

package modeladapter

import (
	"context"
	"errors"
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
