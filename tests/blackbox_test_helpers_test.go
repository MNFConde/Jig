package tests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

type response struct {
	SessionID       string              `json:"session_id"`
	Revision        *int64              `json:"revision"`
	CheckpointID    string              `json:"checkpoint_id"`
	WorkflowVersion string              `json:"workflow_version"`
	Status          string              `json:"status"`
	Diagnostic      string              `json:"diagnostic,omitempty"`
	Events          *[]cliEvent         `json:"events"`
	Checkpoints     *[]cliCheckpoint    `json:"checkpoints"`
	SummaryID       string              `json:"summary_id"`
	Sources         *[]cliMessageSource `json:"sources"`
	Failure         *cliFailure         `json:"failure"`
	Error           *responseError      `json:"error"`
}

type cliEvent struct {
	Seq             int64           `json:"seq"`
	SessionID       string          `json:"session_id"`
	WorkflowVersion string          `json:"workflow_version"`
	Type            string          `json:"type"`
	NodeID          string          `json:"node_id"`
	Step            int             `json:"step"`
	Data            json.RawMessage `json:"data"`
}

type cliFailure struct {
	Events   []cliEvent         `json:"events"`
	Actions  []cliFailureAction `json:"actions"`
	Recovery []string           `json:"recovery"`
}

type cliFailureAction struct {
	Key string `json:"key"`
}

type cliCheckpoint struct {
	ID string `json:"checkpoint_id"`
}

type cliMessageSource struct {
	Text string `json:"text"`
}

type responseError struct {
	Code string `json:"code"`
}

type testCLI struct {
	binary, db, config, dir string
}

func buildJigBinary(t *testing.T) string {
	t.Helper()
	root := jigRepoRoot(t)
	name := "jig"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	binary := filepath.Join(t.TempDir(), name)
	command := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "./cmd/jig")
	command.Dir = root
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build Jig CLI: %v\n%s", err, output)
	}
	return binary
}

func jigRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not find repository go.mod from test working directory")
		}
		dir = parent
	}
}

func newTestCLI(t *testing.T, binary string) testCLI {
	t.Helper()
	dir := t.TempDir()
	return testCLI{
		binary: binary,
		db:     filepath.Join(dir, "state.db"),
		config: filepath.Join(jigRepoRoot(t), "examples", "two-step.json"),
		dir:    dir,
	}
}

func (cli testCLI) invoke(t *testing.T, expected int, args ...string) []byte {
	t.Helper()
	return invokeJig(t, cli.binary, cli.db, expected, args...)
}

func (cli testCLI) result(t *testing.T, expected int, args ...string) response {
	t.Helper()
	var result response
	if err := json.Unmarshal(cli.invoke(t, expected, args...), &result); err != nil {
		t.Fatalf("decode CLI %v response: %v", args, err)
	}
	return result
}

func (cli testCLI) advance(t *testing.T, expected int, verb string, previous response) response {
	t.Helper()
	if previous.Revision == nil {
		t.Fatalf("cannot advance response without a revision: %+v", previous)
	}
	return cli.result(t, expected, "session", verb, "--session", previous.SessionID, "--revision", strconv.FormatInt(*previous.Revision, 10))
}

func (cli *testCLI) replaceCommand(t *testing.T, script string) {
	t.Helper()
	var config map[string]json.RawMessage
	if err := json.Unmarshal(readTestFile(t, cli.config), &config); err != nil {
		t.Fatal(err)
	}
	var nodes []map[string]any
	if err := json.Unmarshal(config["nodes"], &nodes); err != nil {
		t.Fatal(err)
	}
	for _, node := range nodes {
		if node["kind"] == "command" {
			node["argv"] = []string{"sh", "-c", script}
			break
		}
	}
	config["nodes"], _ = json.Marshal(nodes)
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	cli.config = writeTestFile(t, cli.dir, "workflow.json", data)
}

func (cli testCLI) command(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	return exec.CommandContext(t.Context(), cli.binary, append([]string{"--db", cli.db}, args...)...)
}

func (cli testCLI) events(t *testing.T, id string) []cliEvent {
	t.Helper()
	result := cli.result(t, 0, "session", "events", "--session", id)
	if result.Events == nil {
		t.Fatal("events missing from response")
	}
	return *result.Events
}

func (cli testCLI) assertRuns(t *testing.T, n int) {
	t.Helper()
	got := readTestFile(t, filepath.Join(cli.dir, "checks.log"))
	if string(got) != strings.Repeat("verified\n", n) {
		t.Fatalf("want %d command runs, log is %q", n, got)
	}
}

func invokeJig(t *testing.T, binary, database string, expected int, args ...string) []byte {
	t.Helper()
	commandArgs := append([]string{"--db", database}, args...)
	command := exec.CommandContext(t.Context(), binary, commandArgs...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	code := 0
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		} else {
			t.Fatalf("run CLI %v: %v\nstdout=%s\nstderr=%s", args, err, stdout.String(), stderr.String())
		}
	}
	if code != expected {
		t.Fatalf("CLI %v exit=%d want=%d\nstdout=%s\nstderr=%s", args, code, expected, stdout.String(), stderr.String())
	}
	return stdout.Bytes()
}

func assertState(t *testing.T, result response, status string, revision int64, version string) {
	t.Helper()
	if result.SessionID == "" || result.CheckpointID == "" || result.Status != status || result.Revision == nil || *result.Revision != revision || result.WorkflowVersion != version {
		t.Fatalf("want %s revision %d workflow %q, got %+v", status, revision, version, result)
	}
}

func assertError(t *testing.T, result response, code string) {
	t.Helper()
	if result.Error == nil || result.Error.Code != code {
		t.Fatalf("want error %s, got %+v", code, result.Error)
	}
}

func writeTestFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeCLIModelMessage(w http.ResponseWriter, content string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "mock", "object": "chat.completion", "created": 1, "model": "mock",
		"choices": []any{map[string]any{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": "stop",
		}},
	})
}

func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(fmt.Errorf("read %s: %w", path, err))
	}
	return data
}

func assertNodeOrder(t *testing.T, events []cliEvent, step int, want ...string) {
	t.Helper()
	var got []string
	for _, event := range events {
		if event.Step == step && event.NodeID != "" && event.Type != "finished" && event.Type != "failure_diagnostic" {
			got = append(got, event.NodeID)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("step %d nodes %v, want %v", step, got, want)
	}
}

func assertEventStream(t *testing.T, output []byte, after, last int64, state response) {
	t.Helper()
	lines := bytes.Split(bytes.TrimSpace(output), []byte("\n"))
	if len(lines) != int(last-after)+1 {
		t.Fatalf("wrong JSONL length: %q", output)
	}
	for i, line := range lines[:len(lines)-1] {
		var event cliEvent
		if err := json.Unmarshal(line, &event); err != nil || event.Seq != after+1+int64(i) || event.SessionID != state.SessionID {
			t.Fatalf("invalid JSONL event %q: %v", line, err)
		}
	}
	var final struct {
		Type string `json:"type"`
		response
	}
	if err := json.Unmarshal(lines[len(lines)-1], &final); err != nil || final.Type != "result" {
		t.Fatalf("missing terminal JSONL result: %q", output)
	}
	if state.Revision == nil {
		t.Fatalf("expected response revision in state: %+v", state)
	}
	assertState(t, final.response, state.Status, *state.Revision, state.WorkflowVersion)
}

func waitForTestFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}
