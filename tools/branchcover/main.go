// Command branchcover reports runtime coverage for Go if, switch, type-switch,
// and select outcomes. It instruments source files through a Go overlay, so
// the checked-out sources remain unchanged.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

type options struct {
	root          string
	packages      string
	tests         string
	showUncovered bool
}

func main() {
	var opts options
	flag.StringVar(&opts.root, "root", ".", "module directory to inspect; may be a baseline copy")
	flag.StringVar(&opts.packages, "packages", "./...", "Go package patterns to include in the branch report")
	flag.StringVar(&opts.tests, "tests", "./...", "Go package patterns whose tests should run")
	flag.BoolVar(&opts.showUncovered, "show-uncovered", false, "list each uncovered or unmeasured outcome")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: branchcover [flags]")
		fmt.Fprintln(os.Stderr, "Reports runtime branch outcomes for if, switch, type-switch, and select statements.")
		fmt.Fprintln(os.Stderr, "Example: go run ./tools/branchcover --root /tmp/jig-baseline --packages './core/... ./tui/...'")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}

	if err := run(opts, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(opts options, stdout, stderr io.Writer) error {
	root, err := filepath.Abs(opts.root)
	if err != nil {
		return fmt.Errorf("resolve module root: %w", err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return fmt.Errorf("module root %q has no readable go.mod: %w", root, err)
	}
	packagePatterns := strings.Fields(opts.packages)
	testPatterns := strings.Fields(opts.tests)
	if len(packagePatterns) == 0 || len(testPatterns) == 0 {
		return errors.New("package and test patterns must not be empty")
	}

	selected, err := listPackages(root, packagePatterns)
	if err != nil {
		return fmt.Errorf("list branch packages: %w", err)
	}
	testPackages, err := listPackages(root, testPatterns)
	if err != nil {
		return fmt.Errorf("list test packages: %w", err)
	}
	allPackages, err := listPackages(root, []string{"./..."})
	if err != nil {
		return fmt.Errorf("list module packages: %w", err)
	}
	allByPath := make(map[string]goPackage, len(allPackages))
	for _, pkg := range allPackages {
		allByPath[pkg.ImportPath] = pkg
	}

	workDir, err := os.MkdirTemp("", "jig-branchcover-")
	if err != nil {
		return fmt.Errorf("create temporary workspace: %w", err)
	}
	defer os.RemoveAll(workDir)
	branchDir := filepath.Join(workDir, "counts")
	if err := os.Mkdir(branchDir, 0o700); err != nil {
		return fmt.Errorf("create counter directory: %w", err)
	}

	plan, err := makeOverlay(root, selected, testPackages, allByPath, workDir)
	if err != nil {
		return fmt.Errorf("prepare branch instrumentation: %w", err)
	}
	overlayPath := filepath.Join(workDir, "overlay.json")
	overlayJSON, err := json.Marshal(overlayFile{Replace: plan.overlay})
	if err != nil {
		return fmt.Errorf("encode source overlay: %w", err)
	}
	if err := os.WriteFile(overlayPath, overlayJSON, 0o600); err != nil {
		return fmt.Errorf("write source overlay: %w", err)
	}

	cmd := exec.Command("go", append([]string{"test", "-count=1", "-overlay=" + overlayPath}, testPatterns...)...)
	cmd.Dir = root
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = replaceEnv(os.Environ(), branchCountDirEnv, branchDir)
	testErr := cmd.Run()

	counts, readErr := readCounts(branchDir, plan.branches)
	if readErr != nil {
		return readErr
	}
	report(stdout, plan.branches, counts, opts.showUncovered)
	if testErr != nil {
		return fmt.Errorf("branch coverage test run failed: %w", testErr)
	}
	return nil
}

type overlayFile struct {
	Replace map[string]string `json:"Replace"`
}

type instrumentationPlan struct {
	overlay  map[string]string
	branches []branch
}

func makeOverlay(root string, selected, testPackages []goPackage, all map[string]goPackage, workDir string) (instrumentationPlan, error) {
	plan := instrumentationPlan{overlay: make(map[string]string)}
	selected = sortedPackages(selected)
	selectedByPath := make(map[string]goPackage, len(selected))
	for _, pkg := range selected {
		selectedByPath[pkg.ImportPath] = pkg
	}

	for _, pkg := range selected {
		if hasTestMain(pkg) {
			for _, file := range packageSourceFiles(pkg) {
				branches, err := enumerateBranches(root, pkg, file)
				if err != nil {
					return instrumentationPlan{}, err
				}
				for i := range branches {
					branches[i].Unsupported = "package defines TestMain"
					plan.branches = append(plan.branches, branches[i])
				}
			}
			continue
		}

		pkgBranches := make([]branch, 0)
		fileContents := make(map[string][]byte)
		for _, file := range packageSourceFiles(pkg) {
			branches, transformed, err := instrumentFile(root, pkg, file, len(pkgBranches), helperNames(pkg.ImportPath))
			if err != nil {
				return instrumentationPlan{}, err
			}
			if len(branches) == 0 {
				continue
			}
			pkgBranches = append(pkgBranches, branches...)
			fileContents[file] = transformed
		}
		if len(pkgBranches) == 0 {
			continue
		}
		for i := range pkgBranches {
			pkgBranches[i].ID = i
			pkgBranches[i].Package = pkg.ImportPath
			plan.branches = append(plan.branches, pkgBranches[i])
		}

		names := helperNames(pkg.ImportPath)
		for file, content := range fileContents {
			target := filepath.Join(pkg.Dir, file)
			replacement := filepath.Join(workDir, "sources", names.key, filepath.Base(file))
			if err := os.MkdirAll(filepath.Dir(replacement), 0o700); err != nil {
				return instrumentationPlan{}, fmt.Errorf("create overlay source directory: %w", err)
			}
			if err := os.WriteFile(replacement, content, 0o600); err != nil {
				return instrumentationPlan{}, fmt.Errorf("write instrumented source %q: %w", file, err)
			}
			plan.overlay[target] = replacement
		}

		helperPath := filepath.Join(pkg.Dir, names.sourceFile)
		helperReplacement := filepath.Join(workDir, "helpers", names.key+".go")
		if err := os.MkdirAll(filepath.Dir(helperReplacement), 0o700); err != nil {
			return instrumentationPlan{}, fmt.Errorf("create helper directory: %w", err)
		}
		if err := os.WriteFile(helperReplacement, generatedHelper(pkg.Name, len(pkgBranches), names), 0o600); err != nil {
			return instrumentationPlan{}, fmt.Errorf("write helper for %s: %w", pkg.ImportPath, err)
		}
		plan.overlay[helperPath] = helperReplacement
	}

	targets := make([]goPackage, 0, len(selectedByPath))
	for _, pkg := range selectedByPath {
		if len(branchesForPackage(plan.branches, pkg.ImportPath)) != 0 && !hasTestMain(pkg) && pkg.Name != "main" {
			targets = append(targets, pkg)
		}
	}
	targets = sortedPackages(targets)

	for _, testPkg := range sortedPackages(testPackages) {
		if hasTestMain(testPkg) || !hasAnyTests(testPkg) {
			continue
		}
		deps := dependencyClosure(testPkg, all)
		imports := make([]goPackage, 0)
		for _, target := range targets {
			if target.ImportPath != testPkg.ImportPath && deps[target.ImportPath] {
				imports = append(imports, target)
			}
		}
		if !hasSelectedSelfBranch(plan.branches, testPkg.ImportPath) && len(imports) == 0 {
			continue
		}
		names := helperNames(testPkg.ImportPath)
		testMainPath := filepath.Join(testPkg.Dir, names.testFile)
		testMainReplacement := filepath.Join(workDir, "testmains", names.key+"_test.go")
		if err := os.MkdirAll(filepath.Dir(testMainReplacement), 0o700); err != nil {
			return instrumentationPlan{}, fmt.Errorf("create test main directory: %w", err)
		}
		if err := os.WriteFile(testMainReplacement, generatedTestMain(testPkg, imports, hasSelectedSelfBranch(plan.branches, testPkg.ImportPath)), 0o600); err != nil {
			return instrumentationPlan{}, fmt.Errorf("write generated TestMain for %s: %w", testPkg.ImportPath, err)
		}
		plan.overlay[testMainPath] = testMainReplacement
	}

	return plan, nil
}

func packageSourceFiles(pkg goPackage) []string {
	files := append([]string(nil), pkg.GoFiles...)
	files = append(files, pkg.CgoFiles...)
	sort.Strings(files)
	return files
}

func sortedPackages(packages []goPackage) []goPackage {
	out := append([]goPackage(nil), packages...)
	sort.Slice(out, func(i, j int) bool { return out[i].ImportPath < out[j].ImportPath })
	return out
}

func hasSelectedSelfBranch(branches []branch, importPath string) bool {
	for _, b := range branches {
		if b.Package == importPath && b.Unsupported == "" {
			return true
		}
	}
	return false
}

func branchesForPackage(branches []branch, importPath string) []branch {
	var found []branch
	for _, b := range branches {
		if b.Package == importPath {
			found = append(found, b)
		}
	}
	return found
}

func listPackages(root string, patterns []string) ([]goPackage, error) {
	args := []string{"list", "-json"}
	args = append(args, patterns...)
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	output, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("go %s: %s", strings.Join(args, " "), strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, fmt.Errorf("go %s: %w", strings.Join(args, " "), err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(output)))
	var packages []goPackage
	seen := make(map[string]bool)
	for {
		var pkg goPackage
		if err := decoder.Decode(&pkg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("decode go list output: %w", err)
		}
		if pkg.ImportPath == "" || seen[pkg.ImportPath] {
			continue
		}
		seen[pkg.ImportPath] = true
		packages = append(packages, pkg)
	}
	return sortedPackages(packages), nil
}

func replaceEnv(env []string, name, value string) []string {
	prefix := name + "="
	for i, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

func hasAnyTests(pkg goPackage) bool {
	return len(pkg.TestGoFiles) != 0 || len(pkg.XTestGoFiles) != 0
}

func hasTestMain(pkg goPackage) bool {
	files := append(append([]string(nil), pkg.TestGoFiles...), pkg.XTestGoFiles...)
	for _, file := range files {
		path := filepath.Join(pkg.Dir, file)
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, path, nil, parser.AllErrors)
		if err != nil {
			continue
		}
		for _, decl := range parsed.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "TestMain" {
				return true
			}
		}
	}
	return false
}

func dependencyClosure(pkg goPackage, all map[string]goPackage) map[string]bool {
	seen := make(map[string]bool)
	stack := append([]string(nil), pkg.Imports...)
	stack = append(stack, pkg.TestImports...)
	stack = append(stack, pkg.XTestImports...)
	for len(stack) != 0 {
		last := len(stack) - 1
		importPath := stack[last]
		stack = stack[:last]
		if seen[importPath] {
			continue
		}
		seen[importPath] = true
		dependency, ok := all[importPath]
		if !ok {
			continue
		}
		stack = append(stack, dependency.Imports...)
	}
	return seen
}

func readCounts(dir string, branches []branch) (map[string]map[int]uint64, error) {
	counts := make(map[string]map[int]uint64)
	for _, b := range branches {
		if b.Unsupported != "" {
			continue
		}
		if counts[b.Package] == nil {
			counts[b.Package] = make(map[int]uint64)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read branch counter output: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".txt") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("read branch counter %q: %w", entry.Name(), err)
		}
		parts := strings.SplitN(strings.TrimSuffix(entry.Name(), ".txt"), "-", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid branch counter name %q", entry.Name())
		}
		pkgPath, ok := packagePathByKey(parts[0], branches)
		if !ok {
			continue
		}
		if counts[pkgPath] == nil {
			counts[pkgPath] = make(map[int]uint64)
		}
		for lineNo, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if line == "" {
				continue
			}
			var id int
			var hits uint64
			if _, err := fmt.Sscanf(line, "%d %d", &id, &hits); err != nil {
				return nil, fmt.Errorf("parse branch counter %q line %d: %w", entry.Name(), lineNo+1, err)
			}
			counts[pkgPath][id] += hits
		}
	}
	return counts, nil
}

func packagePathByKey(key string, branches []branch) (string, bool) {
	for _, b := range branches {
		if helperNames(b.Package).key == key {
			return b.Package, true
		}
	}
	return "", false
}
