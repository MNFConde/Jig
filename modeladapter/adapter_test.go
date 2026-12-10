package modeladapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"jig/workflow"
)

func TestRespondToInputHandlesModelResponses(t *testing.T) {
	var status int
	var answer string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			http.Error(w, "private upstream detail", status)
			return
		}
		writeMessage(t, w, answer)
	}))
	defer server.Close()
	config := workflow.ModelConfig{Model: "mock", BaseURL: server.URL + "/v1", TimeoutMS: 2000}
	answer = `{"kind":"clarification","text":"请补充范围"}`
	got, err := RespondToInput(context.Background(), config, "帮我处理")
	if err != nil || got != answer {
		t.Fatalf("response=%q err=%v", got, err)
	}
	answer = " "
	if _, err := RespondToInput(context.Background(), config, "你好"); !errors.Is(err, ErrModelRequest) {
		t.Fatalf("empty response error=%v", err)
	}
	status = http.StatusUnauthorized
	if _, err := RespondToInput(context.Background(), config, "你好"); !errors.Is(err, ErrModelRequest) || strings.Contains(err.Error(), "private upstream detail") {
		t.Fatalf("unsafe request error=%v", err)
	}
	config.APIKeyEnv = "JIG_TEST_MISSING_INPUT_KEY"
	t.Setenv(config.APIKeyEnv, "")
	if _, err := RespondToInput(context.Background(), config, "你好"); err == nil {
		t.Fatal("missing credential accepted")
	}
}

func TestAgentUsesReadToolAndReviewSpecialist(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("private source content"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIG_TEST_MODEL_KEY", "test-secret")
	var requests atomic.Int32
	var authSeen atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer test-secret" {
			authSeen.Store(true)
		}
		var payload struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		step := requests.Add(1)
		switch step {
		case 1:
			writeToolCallStream(t, w, "jig_review_specialist", `{"request":"Review notes.txt"}`)
		case 2:
			writeToolCallStream(t, w, "read_file", `{"path":"notes.txt"}`)
		case 3:
			writeMessageStream(t, w, "Review found one concern in notes.txt.")
		case 4:
			writeMessageStream(t, w, "Reviewed notes.txt and found one concern.")
		default:
			t.Errorf("unexpected model request %d; roles=%v", step, payload.Messages)
			writeMessage(t, w, "unexpected")
		}
	}))
	defer server.Close()

	var logs strings.Builder
	var streamed strings.Builder
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })
	agent, err := NewAgent(context.Background(), workflow.ModelConfig{
		Model: "mock-model", BaseURL: server.URL + "/v1", APIKeyEnv: "JIG_TEST_MODEL_KEY", TimeoutMS: 2000,
	}, dir)
	if err != nil {
		t.Fatalf("agent: %v (requests=%d)", err, requests.Load())
	}
	result, err := agent(context.Background(), workflow.AgentInput{
		NodeID: "review", Kind: workflow.KindAgent, Prompt: "Review the input",
		Step: 1, StepID: "review-step", StepTitle: "Review", Plan: []workflow.PlanStep{{ID: "review-step", Title: "Review"}},
		EmitOutput: func(text string) { streamed.WriteString(text) },
	})
	if err != nil {
		t.Fatalf("run agent: %v; requests=%d; logs=%s", err, requests.Load(), logs.String())
	}
	if result != "Reviewed notes.txt and found one concern." {
		t.Fatalf("unexpected result %q", result)
	}
	if streamed.String() != result {
		t.Fatalf("streamed output=%q result=%q", streamed.String(), result)
	}
	if requests.Load() != 4 {
		t.Fatalf("expected main agent, review specialist and read tool calls; got %d requests", requests.Load())
	}
	if !authSeen.Load() {
		t.Fatal("expected credential to be resolved and sent at runtime")
	}
	if strings.Contains(logs.String(), "test-secret") || strings.Contains(logs.String(), "private source content") {
		t.Fatalf("sensitive value appeared in logs: %s", logs.String())
	}
}

func TestSplitRunsOneModelTurn(t *testing.T) {
	dir := t.TempDir()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writeMessageStream(t, w, `{"steps":[{"id":"inspect","title":"Inspect inputs"}]}`)
	}))
	defer server.Close()
	agent, err := NewAgent(context.Background(), workflow.ModelConfig{Model: "mock", BaseURL: server.URL + "/v1", TimeoutMS: 1000}, dir)
	if err != nil {
		t.Fatal(err)
	}
	var streamed strings.Builder
	got, err := agent(context.Background(), workflow.AgentInput{NodeID: "split", Kind: workflow.KindSplit, Prompt: "Split", EmitOutput: func(text string) { streamed.WriteString(text) }})
	if err != nil {
		t.Fatal(err)
	}
	if got != `{"steps":[{"id":"inspect","title":"Inspect inputs"}]}` || requests.Load() != 1 {
		t.Fatalf("response=%q requests=%d", got, requests.Load())
	}
	if streamed.String() != got {
		t.Fatalf("streamed output=%q response=%q", streamed.String(), got)
	}
}

func TestModelTimeoutHasStableError(t *testing.T) {
	dir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		writeMessage(t, w, "late")
	}))
	defer server.Close()
	agent, err := NewAgent(context.Background(), workflow.ModelConfig{Model: "mock", BaseURL: server.URL + "/v1", TimeoutMS: 10}, dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = agent(context.Background(), workflow.AgentInput{NodeID: "phase", Kind: workflow.KindAgent})
	if !errors.Is(err, ErrModelTimeout) {
		t.Fatalf("expected ErrModelTimeout, got %v", err)
	}
}

func TestSensitiveServerErrorIsSanitized(t *testing.T) {
	dir := t.TempDir()
	const secret = "secret-from-transport-body"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, secret)
	}))
	defer server.Close()
	t.Setenv("JIG_TEST_MODEL_KEY", "secret-in-header")
	var logs strings.Builder
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })
	agent, err := NewAgent(context.Background(), workflow.ModelConfig{Model: "mock", BaseURL: server.URL + "/v1", APIKeyEnv: "JIG_TEST_MODEL_KEY", TimeoutMS: 1000}, dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = agent(context.Background(), workflow.AgentInput{NodeID: "phase", Kind: workflow.KindAgent})
	if !errors.Is(err, ErrModelRequest) || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "secret-in-header") {
		t.Fatalf("transport detail was not sanitized: %v", err)
	}
	if strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), "secret-in-header") {
		t.Fatalf("sensitive transport value appeared in logs: %s", logs.String())
	}
}

func TestFailureCategoriesNeverExposeUpstreamDetails(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   string
	}{
		{401, "authentication"}, {404, "configuration"}, {429, "rate_limit"}, {500, "service"}, {418, "unknown"},
	} {
		err := safeFailure(ErrModelRequest, &openai.APIError{HTTPStatusCode: tc.status, Message: "secret response"})
		if !errors.Is(err, ErrModelRequest) || FailureReason(err) != tc.want || strings.Contains(err.Error(), "secret") {
			t.Fatalf("status %d: %v, reason %q", tc.status, err, FailureReason(err))
		}
		specialist := safeFailure(ErrSpecialist, err)
		if !errors.Is(specialist, ErrSpecialist) || FailureReason(specialist) != tc.want || strings.Contains(specialist.Error(), "secret") {
			t.Fatalf("specialist status %d: %v", tc.status, specialist)
		}
	}
}

func TestForDefinitionWithoutModelUsesFixedAgent(t *testing.T) {
	agent, err := ForDefinition(context.Background(), nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got, err := agent(context.Background(), workflow.AgentInput{Kind: workflow.KindSplit})
	if err != nil || got != `{"steps":[{"id":"step-1","title":"Complete requested work"}]}` {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestForDefinitionWithModelReportsMissingCredential(t *testing.T) {
	t.Setenv("JIG_TEST_EMPTY_MODEL_KEY", "")
	_, err := ForDefinition(context.Background(), &workflow.ModelConfig{
		Model: "mock-model", BaseURL: "http://127.0.0.1:1/v1", APIKeyEnv: "JIG_TEST_EMPTY_MODEL_KEY",
	}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), `model.api_key_env`) || !strings.Contains(err.Error(), `JIG_TEST_EMPTY_MODEL_KEY`) {
		t.Fatalf("missing credential error = %v", err)
	}
}

func TestNewAgentConfigurationDefaultsAndValidation(t *testing.T) {
	t.Run("zero timeout uses default", func(t *testing.T) {
		_, err := NewAgent(nil, workflow.ModelConfig{
			Model: "mock-model", BaseURL: "http://127.0.0.1:1/v1",
		}, t.TempDir())
		if err != nil {
			t.Fatalf("construct agent with default timeout: %v", err)
		}
	})

	t.Run("negative timeout is rejected", func(t *testing.T) {
		_, err := NewAgent(context.Background(), workflow.ModelConfig{
			Model: "mock-model", BaseURL: "http://127.0.0.1:1/v1", TimeoutMS: -1,
		}, t.TempDir())
		if err == nil || err.Error() != "model timeout_ms must be positive" {
			t.Fatalf("negative timeout error = %v", err)
		}
	})
}

func TestMakeRequestIncludesWorkflowContext(t *testing.T) {
	request := makeRequest(workflow.AgentInput{
		NodeID: "review", Kind: workflow.KindAgent, Prompt: "Check the patch", Step: 2,
		StepID: "review-2", StepTitle: "Review implementation",
		Plan:       []workflow.PlanStep{{ID: "review-2", Title: "Review implementation"}},
		Messages:   []string{"First note", "Second note"},
		TestResult: &workflow.CommandResult{ExitCode: 1, Stderr: "failure details"},
	})
	want := "Node: review\nKind: agent\n" +
		"Step ID: review-2\nStep: 2\nTitle: Review implementation\n" +
		"Stage instructions:\nCheck the patch\n" +
		`Accepted plan: [{"id":"review-2","title":"Review implementation"}]` + "\n" +
		"Prior workflow context:\nFirst note\n---\nSecond note\n" +
		"Command result:\n{\"exit_code\":1,\"stdout\":\"\",\"stderr\":\"failure details\",\"stdout_truncated\":false,\"stderr_truncated\":false}\n"
	if request != want {
		t.Fatalf("request:\n%s\nwant:\n%s", request, want)
	}
}

func TestObservedToolDelegatesMetadataAndSuccessfulCall(t *testing.T) {
	info := &schema.ToolInfo{Name: "test_tool"}
	observed := observedTool{delegate: stubInvokableTool{info: info, result: "done"}, name: "test_tool"}
	gotInfo, err := observed.Info(context.Background())
	if err != nil || gotInfo != info {
		t.Fatalf("Info() = %p, %v; want %p, nil", gotInfo, err, info)
	}
	got, err := observed.InvokableRun(context.Background(), `{}`)
	if err != nil || got != "done" {
		t.Fatalf("InvokableRun() = %q, %v; want %q, nil", got, err, "done")
	}
}

func TestObservedToolSanitizesSpecialistFailure(t *testing.T) {
	const secret = "sensitive-specialist-response"
	var logs bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })
	observed := observedTool{delegate: stubInvokableTool{err: errors.New(secret)}, name: "jig_review_specialist"}
	_, err := observed.InvokableRun(context.Background(), `{}`)
	if !errors.Is(err, ErrSpecialist) || strings.Contains(err.Error(), secret) {
		t.Fatalf("specialist error was not classified and sanitized: %v", err)
	}
	if strings.Contains(logs.String(), secret) || !strings.Contains(logs.String(), "specialist_failed") {
		t.Fatalf("specialist log was not sanitized or classified: %s", logs.String())
	}
}

func TestLogObservationUsesStableFailureMetadata(t *testing.T) {
	var logs bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })
	logObservation(workflow.AgentInput{
		NodeID: "review", StepID: "step-3", Prompt: "prompt-secret",
	}, 1500*time.Millisecond, "error", "tool_failed")
	if !strings.Contains(logs.String(), "node_id=review") || !strings.Contains(logs.String(), "step_id=step-3") || !strings.Contains(logs.String(), "error_code=tool_failed") {
		t.Fatalf("observation omitted stable metadata: %s", logs.String())
	}
	if strings.Contains(logs.String(), "prompt-secret") {
		t.Fatalf("observation included prompt content: %s", logs.String())
	}
}

type stubInvokableTool struct {
	info   *schema.ToolInfo
	result string
	err    error
}

func (s stubInvokableTool) Info(context.Context) (*schema.ToolInfo, error) { return s.info, nil }
func (s stubInvokableTool) InvokableRun(context.Context, string, ...tool.Option) (string, error) {
	return s.result, s.err
}

func TestReadToolRejectsEscapeAndSpecialFiles(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	baseTool, err := readFileTool(dir)
	if err != nil {
		t.Fatal(err)
	}
	reader := baseTool.(tool.InvokableTool)
	for _, path := range []string{"../outside.txt", outside, "."} {
		started := time.Now()
		if _, err := reader.InvokableRun(context.Background(), fmt.Sprintf(`{"path":%q}`, path)); !errors.Is(err, ErrReadTool) {
			t.Fatalf("expected %q to be rejected", path)
		}
		if time.Since(started) > time.Second {
			t.Fatalf("read of %q blocked", path)
		}
	}
	t.Run("symlink escape", func(t *testing.T) {
		if err := os.Symlink(outside, filepath.Join(dir, "linked.txt")); err != nil {
			t.Skipf("creating symlink is unavailable: %v", err)
		}
		if _, err := reader.InvokableRun(context.Background(), `{"path":"linked.txt"}`); !errors.Is(err, ErrReadTool) {
			t.Fatalf("symlink escape was accepted: %v", err)
		}
	})
}

func TestReadToolReadsTextAndEnforcesRegularFileAndSizeLimits(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	const text = "read-only source content"
	if err := os.WriteFile(filepath.Join(dir, "nested", "notes.txt"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "at-limit.txt"), bytes.Repeat([]byte("y"), maxReadBytes), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "too-large.txt"), bytes.Repeat([]byte("x"), maxReadBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	baseTool, err := readFileTool(dir)
	if err != nil {
		t.Fatal(err)
	}
	reader := baseTool.(tool.InvokableTool)
	output, err := reader.InvokableRun(context.Background(), `{"path":"nested/notes.txt"}`)
	if err != nil {
		t.Fatalf("read regular file: %v", err)
	}
	var result readOutput
	if err := json.Unmarshal([]byte(output), &result); err != nil || result.Content != text {
		t.Fatalf("read result = %q, error=%v", output, err)
	}
	output, err = reader.InvokableRun(context.Background(), `{"path":"at-limit.txt"}`)
	if err != nil {
		t.Fatalf("read exactly %d bytes: %v", maxReadBytes, err)
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil || len(result.Content) != maxReadBytes {
		t.Fatalf("exact-limit result length = %d, error=%v", len(result.Content), err)
	}
	for _, path := range []string{"nested", "too-large.txt"} {
		if _, err := reader.InvokableRun(context.Background(), fmt.Sprintf(`{"path":%q}`, path)); !errors.Is(err, ErrReadTool) {
			t.Errorf("expected %q to be rejected with ErrReadTool, got %v", path, err)
		}
	}
}

func TestReadToolReportsUnavailableWorkingDirectory(t *testing.T) {
	baseTool, err := readFileTool(filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := baseTool.(tool.InvokableTool).InvokableRun(context.Background(), `{"path":"notes.txt"}`); !errors.Is(err, ErrReadTool) {
		t.Fatalf("missing working directory error = %v", err)
	}
}

func writeToolCall(t *testing.T, w http.ResponseWriter, name, args string) {
	t.Helper()
	writeResponse(t, w, map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
		map[string]any{"id": fmt.Sprintf("call_%s", name), "type": "function", "function": map[string]string{"name": name, "arguments": args}},
	}}, "tool_calls")
}

func writeToolCallStream(t *testing.T, w http.ResponseWriter, name, args string) {
	t.Helper()
	writeStreamResponse(t, w, map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
		map[string]any{"index": 0, "id": fmt.Sprintf("call_%s", name), "type": "function", "function": map[string]string{"name": name, "arguments": args}},
	}}, "tool_calls")
}

func writeMessage(t *testing.T, w http.ResponseWriter, content string) {
	t.Helper()
	writeResponse(t, w, map[string]any{"role": "assistant", "content": content}, "stop")
}

func writeMessageStream(t *testing.T, w http.ResponseWriter, content string) {
	t.Helper()
	writeStreamResponse(t, w, map[string]any{"role": "assistant", "content": content}, "stop")
}

func writeResponse(t *testing.T, w http.ResponseWriter, message map[string]any, finish string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"id": "chatcmpl-test", "object": "chat.completion", "created": 1, "model": "mock",
		"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}},
	}); err != nil {
		t.Errorf("encode response: %v", err)
	}
}

func writeStreamResponse(t *testing.T, w http.ResponseWriter, delta map[string]any, finish string) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := map[string]any{
		"id": "chatcmpl-test", "object": "chat.completion.chunk", "created": 1, "model": "mock",
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
	}
	encoded, err := json.Marshal(chunk)
	if err != nil {
		t.Errorf("encode response: %v", err)
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", encoded)
}
