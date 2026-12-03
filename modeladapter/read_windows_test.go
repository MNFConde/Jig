package modeladapter

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudwego/eino/components/tool"
)

func TestReadToolRejectsWindowsDeviceNames(t *testing.T) {
	baseTool, err := readFileTool(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{`{"path":"NUL"}`, `{"path":"COM1.txt"}`} {
		if _, err := baseTool.(tool.InvokableTool).InvokableRun(context.Background(), name); !errors.Is(err, ErrReadTool) {
			t.Fatalf("device path %s accepted: %v", name, err)
		}
	}
}
