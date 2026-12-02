package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// This acceptance uses a built CLI binary and one fresh process per operation.
// The mock server supplies only deterministic model responses and injected faults.
func TestPhase3FailureDiagnosticsAcrossCLIProcesses(t *testing.T) {
	binary := filepathForTestBinary(t)
	for _, scenario := range []string{"model_timeout", "specialist_callback_failure"} {
		t.Run(scenario, func(t *testing.T) {
			var reviewCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				request := string(body)
				switch {
				case strings.Contains(request, "Node: plan"):
					writeCLIModelMessage(w, "Planning complete.")
				case strings.Contains(request, "Node: split"):
					writeCLIModelMessage(w, `{"steps":[{"id":"inspect","title":"Inspect"}]}`)
				case scenario == "model_timeout" && strings.Contains(request, "Node: review"):
					time.Sleep(500 * time.Millisecond)
					writeCLIModelMessage(w, "Reviewed.")
				case scenario == "specialist_callback_failure" && strings.Contains(request, "Node: review") && reviewCalls.Add(1) == 1:
					writeCLIModelToolCall(w, "jig_review_specialist", `{"request":"Review this step"}`)
				case scenario == "specialist_callback_failure":
					reviewCalls.Add(1)
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = fmt.Fprint(w, "injected review callback failure")
				default:
					t.Errorf("unexpected mock model request: %s", request)
					writeCLIModelMessage(w, "unexpected")
				}
			}))
			defer server.Close()

			cli := newTestCLI(t, binary)
			timeoutMS := 1000
			if scenario == "model_timeout" {
				timeoutMS = 180
			}
			definition := fmt.Sprintf(`{"schema_version":2,"start":"plan","model":{"model":"mock","base_url":%q,"timeout_ms":%d},"nodes":[{"id":"plan","kind":"plan","prompt":"Plan."},{"id":"split","kind":"split","prompt":"Split."},{"id":"review","kind":"agent","prompt":"Review the task."},{"id":"step_end","kind":"step_end"},{"id":"finish","kind":"finish"}],"edges":[{"from":"plan","to":"split","when":"next"},{"from":"split","to":"review","when":"next"},{"from":"review","to":"step_end","when":"next"},{"from":"step_end","to":"review","when":"more_steps"},{"from":"step_end","to":"finish","when":"done"}]}`, server.URL+"/v1", timeoutMS)
			cli.config = writeTestFile(t, cli.dir, "workflow.json", []byte(definition))
			published := cli.result(t, 0, "workflow", "publish", cli.config)
			start := cli.result(t, 0, "session", "create", "--workdir", cli.dir)
			assertState(t, start, "ready", 0, published.WorkflowVersion)

			// This process injects a real OpenAI-compatible HTTP failure through Jig's model adapter.
			failed := cli.advance(t, 1, "step", start)
			if failed.Status != "failed" || failed.Revision == nil || *failed.Revision != 1 || failed.Error == nil || failed.Error.Code != "execution_error" {
				t.Fatalf("faulting CLI process result = %+v", failed)
			}
			if failed.WorkflowVersion != published.WorkflowVersion {
				t.Fatalf("failure changed bound workflow version: %+v", failed)
			}

			// A separate CLI process opens the same SQLite file and reads committed diagnostics.
			diagnosed := cli.result(t, 0, "session", "failure", "--session", start.SessionID)
			if diagnosed.Failure == nil || diagnosed.Status != "failed" || len(diagnosed.Failure.Events) != 1 {
				t.Fatalf("cross-process failure query = %+v", diagnosed)
			}
			event := diagnosed.Failure.Events[0]
			if event.NodeID != "review" || event.Step != 1 {
				t.Fatalf("failure node/step = %q/%d, want review/1", event.NodeID, event.Step)
			}
			wantCode := "model_timeout"
			if scenario == "specialist_callback_failure" {
				wantCode = "specialist_failed"
			}
			var detail struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(event.Data, &detail); err != nil || detail.Code != wantCode {
				t.Fatalf("failure code = %q, data=%s, err=%v", detail.Code, event.Data, err)
			}
			if !slices.Contains(diagnosed.Failure.Recovery, "retry") {
				t.Fatalf("retry operation missing from cross-process diagnostic: %+v", diagnosed.Failure.Recovery)
			}
			if diagnosed.WorkflowVersion != published.WorkflowVersion {
				t.Fatalf("failure query lost original workflow binding: %+v", diagnosed)
			}
		})
	}
}

func filepathForTestBinary(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "jig")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build Jig CLI: %v\n%s", err, out)
	}
	return binary
}

func writeCLIModelToolCall(w http.ResponseWriter, name, arguments string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "mock", "object": "chat.completion", "created": 1, "model": "mock",
		"choices": []any{map[string]any{"index": 0, "message": map[string]any{
			"role": "assistant", "content": "", "tool_calls": []any{map[string]any{
				"id": "review_call", "type": "function", "function": map[string]any{"name": name, "arguments": arguments},
			}},
		}, "finish_reason": "tool_calls"}},
	})
}
