package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUncoveredOutcomesAreOptional(t *testing.T) {
	items := []branch{{Package: "example.test/pkg", File: "branch.go", Line: 12, Construct: "if", Outcome: "false"}}
	var summary bytes.Buffer
	report(&summary, items, nil, false)
	if strings.Contains(summary.String(), "branch.go:12") {
		t.Fatalf("default report includes a branch location:\n%s", summary.String())
	}
	var details bytes.Buffer
	report(&details, items, nil, true)
	if !strings.Contains(details.String(), "branch.go:12 if false") {
		t.Fatalf("detailed report omitted the uncovered outcome:\n%s", details.String())
	}
}

func TestRuntimeBranchCoverage(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "go.mod"), "module example.test/branchfixture\n\ngo 1.27.4\n")
	if err := os.Mkdir(filepath.Join(root, "lib"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "lib", "lib.go"), `package lib

func Decide(flag bool) int {
	if flag {
		return 1
	}
	return 0
}
`)
	writeTestFile(t, filepath.Join(root, "branch.go"), `package branchfixture

func decide(flag bool) int {
	if flag {
		return 1
	}
	return 2
}

func choose(value int) int {
	switch value {
	case 1:
		return 1
	case 2:
		fallthrough
	case 3:
		return 3
	}
	return 0
}

func decideElse(value int) int {
	if value == 0 {
		return 0
	} else if value == 1 {
		return 1
	} else {
		return 2
	}
}

func chooseDefault(value int) int {
	switch value {
	case 1:
		return 1
	default:
		return 0
	}
}

func chooseType(value any) int {
	switch value.(type) {
	case int:
		return 1
	case string:
		return 2
	}
	return 0
}

func selectReady(channel <-chan int) int {
	select {
	case value := <-channel:
		return value
	default:
		return 0
	}
}
`)
	writeTestFile(t, filepath.Join(root, "branch_test.go"), `package branchfixture

import (
	"testing"
	"example.test/branchfixture/lib"
)

func TestBranches(t *testing.T) {
	if decide(true) != 1 || decide(false) != 2 {
		t.Fatal("if outcomes")
	}
	for _, value := range []int{1, 2, 3, 9} {
		choose(value)
	}
	for _, value := range []int{0, 1, 2} {
		decideElse(value)
	}
	chooseDefault(1)
	chooseDefault(2)
	chooseType(1)
	chooseType("text")
	chooseType(true)
	ready := make(chan int, 1)
	ready <- 7
	selectReady(ready)
	selectReady(make(chan int))
	lib.Decide(true)
	lib.Decide(false)
}
`)

	var stdout, stderr bytes.Buffer
	err := run(options{root: root, packages: "./...", tests: "./..."}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("run branch coverage: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "overall: 19/19 outcomes (100.0%)") {
		t.Fatalf("unexpected report:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), "uncovered outcomes:") {
		t.Fatalf("unexpected uncovered outcomes:\n%s", stdout.String())
	}
}

func writeTestFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRecognizeExistingTestMainWithAbsoluteGoListDirectory(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "entry_test.go"), "package fixture\nimport \"testing\"\nfunc TestMain(m *testing.M) {m.Run()}\n")
	if !hasTestMain(goPackage{Dir: dir, TestGoFiles: []string{"entry_test.go"}}) {
		t.Fatal("would generate conflicting TestMain")
	}
}
