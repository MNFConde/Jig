package modeladapter

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

func TestReadToolRejectsWindowsJunctionEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "inside.txt"), []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(root, "junction")
	if output, err := exec.Command("cmd.exe", "/c", "mklink", "/J", junction, outside).CombinedOutput(); err != nil {
		t.Fatalf("create directory junction: %v: %s", err, output)
	}
	baseTool, err := readFileTool(root)
	if err != nil {
		t.Fatal(err)
	}
	reader := baseTool.(tool.InvokableTool)
	output, err := reader.InvokableRun(t.Context(), `{"path":"inside.txt"}`)
	if err != nil {
		t.Fatalf("read inside file: %v", err)
	}
	var result readOutput
	if err := json.Unmarshal([]byte(output), &result); err != nil || result.Content != "inside" {
		t.Fatalf("inside read = %q, error=%v", output, err)
	}
	_, err = reader.InvokableRun(t.Context(), `{"path":"junction/secret.txt"}`)
	if !errors.Is(err, ErrReadTool) {
		t.Fatalf("junction escape accepted: %v", err)
	}
}
