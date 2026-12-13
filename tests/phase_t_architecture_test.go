package tests

import (
	"os/exec"
	"strings"
	"testing"
)

// Include indirect dependencies: a helper package must not pull the UI into core.
func TestCoreDoesNotImportTerminalUI(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "./core")
	cmd.Dir = ".."
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("inspect core dependency graph: %v", err)
	}
	for _, dep := range strings.Fields(string(output)) {
		if dep == "jig/tui" || strings.HasPrefix(dep, "jig/tui/") || strings.HasPrefix(dep, "github.com/charmbracelet/") {
			t.Errorf("core depends on terminal UI package %s", dep)
		}
	}
}
