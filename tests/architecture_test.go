package tests

import (
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestProductionPackageDependencies(t *testing.T) {
	allowed := map[string]map[string]bool{
		"jig/command":      {},
		"jig/config":       {},
		"jig/workflow":     {"jig/command": true},
		"jig/session":      {"jig/command": true},
		"jig/modeladapter": {"jig/workflow": true},
		"jig/core":         {"jig/command": true, "jig/modeladapter": true, "jig/session": true, "jig/workflow": true},
		"jig/tui":          {"jig/core": true, "jig/session": true, "jig/workflow": true},
		"jig/web":          {"jig/core": true, "jig/session": true, "jig/workflow": true},
		"jig/cmd/jig":      {"jig/config": true, "jig/core": true, "jig/session": true, "jig/tui": true, "jig/web": true},
	}
	cmd := exec.CommandContext(t.Context(), "go", "list", "-json", "./command", "./config", "./workflow", "./session", "./modeladapter", "./core", "./tui", "./web", "./cmd/jig")
	cmd.Dir = ".."
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("inspect package imports: %v", err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(output)))
	seen := make(map[string]bool)
	for {
		var pkg struct {
			ImportPath string
			Imports    []string
		}
		if err := decoder.Decode(&pkg); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("decode package imports: %v", err)
		}
		seen[pkg.ImportPath] = true
		for _, dependency := range pkg.Imports {
			if (dependency == "jig" || strings.HasPrefix(dependency, "jig/")) && !allowed[pkg.ImportPath][dependency] {
				t.Errorf("%s must not import %s", pkg.ImportPath, dependency)
			}
		}
	}
	for pkg := range allowed {
		if !seen[pkg] {
			t.Errorf("package %s was not inspected", pkg)
		}
	}
}

func TestModuleRootContainsNoGoFiles(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("Go files belong in their owning packages, found %v", files)
	}
}
