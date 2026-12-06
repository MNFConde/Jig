package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jig/core"
	"jig/session"
	"jig/workflow"
)

func testAPI(t *testing.T) (*core.Service, http.Handler) {
	t.Helper()
	ctx := context.Background()
	svc, err := core.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	definition, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.PublishWorkflow(ctx, definition); err != nil {
		t.Fatal(err)
	}
	return svc, New(svc)
}

func TestEventsReturnsBatchCursorAndSession(t *testing.T) {
	svc, handler := testAPI(t)
	state, err := svc.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/"+state.ID+"/events?after=0", nil)
	req.Host = "127.0.0.1"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	var got struct {
		Session struct {
			ID       string `json:"session_id"`
			Revision int64  `json:"revision"`
		} `json:"session"`
		Events []struct {
			Seq int64 `json:"seq"`
		} `json:"events"`
		Next int64 `json:"next_cursor"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Session.ID != state.ID || got.Session.Revision != 0 || len(got.Events) != 1 || got.Events[0].Seq != 1 || got.Next != 1 {
		t.Fatalf("unexpected batch: %+v", got)
	}
	emptyReq := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/"+state.ID+"/events?after=1", nil)
	emptyReq.Host = "127.0.0.1"
	emptyResponse := httptest.NewRecorder()
	handler.ServeHTTP(emptyResponse, emptyReq)
	got.Events = nil
	if err := json.Unmarshal(emptyResponse.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Session.Revision != 0 || len(got.Events) != 0 || got.Next != 1 {
		t.Fatalf("unexpected empty batch: %+v", got)
	}
}

func TestSessionsListReturnsCursorPagesAndSummaryMetadata(t *testing.T) {
	svc, handler := testAPI(t)
	ctx := context.Background()
	created := make([]session.Session, 0, 5)
	for range 5 {
		state, err := svc.Create(ctx, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		created = append(created, state)
	}
	request := func(target string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Host = "127.0.0.1"
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	type pageResult struct {
		Items      []session.SessionSummary `json:"items"`
		NextCursor string                   `json:"next_cursor"`
	}
	firstResponse := request("/api/v1/sessions?limit=2")
	if firstResponse.Code != http.StatusOK {
		t.Fatalf("first page status=%d body=%s", firstResponse.Code, firstResponse.Body)
	}
	var first pageResult
	if err := json.Unmarshal(firstResponse.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 2 || first.NextCursor == "" || first.Items[0].ID != created[4].ID || first.Items[1].ID != created[3].ID {
		t.Fatalf("first page = %+v", first)
	}
	if first.Items[0].UpdatedAt == nil || first.Items[0].WorkDir == "" || first.Items[0].WorkflowVersion != created[4].WorkflowVersion {
		t.Fatalf("summary metadata = %+v", first.Items[0])
	}
	secondResponse := request("/api/v1/sessions?limit=2&cursor=" + first.NextCursor)
	var second pageResult
	if secondResponse.Code != http.StatusOK || json.Unmarshal(secondResponse.Body.Bytes(), &second) != nil {
		t.Fatalf("second page status=%d body=%s", secondResponse.Code, secondResponse.Body)
	}
	if len(second.Items) != 2 || second.Items[0].ID != created[2].ID || second.Items[1].ID != created[1].ID || second.NextCursor == "" {
		t.Fatalf("second page = %+v", second)
	}
	lastResponse := request("/api/v1/sessions?limit=2&cursor=" + second.NextCursor)
	var last pageResult
	if lastResponse.Code != http.StatusOK || json.Unmarshal(lastResponse.Body.Bytes(), &last) != nil {
		t.Fatalf("last page status=%d body=%s", lastResponse.Code, lastResponse.Body)
	}
	if len(last.Items) != 1 || last.Items[0].ID != created[0].ID || last.NextCursor != "" {
		t.Fatalf("last page = %+v", last)
	}
	for _, target := range []string{"/api/v1/sessions?limit=0", "/api/v1/sessions?limit=101", "/api/v1/sessions?cursor=bad"} {
		response := request(target)
		if response.Code != http.StatusBadRequest {
			t.Errorf("%s status=%d body=%s", target, response.Code, response.Body)
		}
	}
}

func TestEventsOptionalLimitPaginatesAndKeepsDefaultBatch(t *testing.T) {
	svc, handler := testAPI(t)
	ctx := context.Background()
	state, err := svc.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"first", "second", "third"} {
		state, err = svc.Append(ctx, state.ID, state.Revision, text)
		if err != nil {
			t.Fatal(err)
		}
	}
	request := func(target string) (*httptest.ResponseRecorder, struct {
		Events []session.Event `json:"events"`
		Next   int64           `json:"next_cursor"`
	}) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Host = "127.0.0.1"
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		var got struct {
			Events []session.Event `json:"events"`
			Next   int64           `json:"next_cursor"`
		}
		if response.Code == http.StatusOK {
			if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
		}
		return response, got
	}
	first, firstPage := request("/api/v1/sessions/" + state.ID + "/events?after=0&limit=2")
	if first.Code != http.StatusOK || len(firstPage.Events) != 2 || firstPage.Events[0].Seq != 1 || firstPage.Events[1].Seq != 2 || firstPage.Next != 2 {
		t.Fatalf("first page status=%d events=%+v next=%d", first.Code, firstPage.Events, firstPage.Next)
	}
	second, secondPage := request("/api/v1/sessions/" + state.ID + "/events?after=2&limit=2")
	if second.Code != http.StatusOK || len(secondPage.Events) != 2 || secondPage.Events[0].Seq != 3 || secondPage.Events[1].Seq != 4 || secondPage.Next != 4 {
		t.Fatalf("second page status=%d events=%+v next=%d", second.Code, secondPage.Events, secondPage.Next)
	}
	unbounded, all := request("/api/v1/sessions/" + state.ID + "/events?after=0")
	if unbounded.Code != http.StatusOK || len(all.Events) != 4 || all.Next != 4 {
		t.Fatalf("default batch status=%d events=%+v next=%d", unbounded.Code, all.Events, all.Next)
	}
	for _, target := range []string{"/api/v1/sessions/" + state.ID + "/events?limit=0", "/api/v1/sessions/" + state.ID + "/events?limit=1001"} {
		response, _ := request(target)
		if response.Code != http.StatusBadRequest {
			t.Errorf("%s status=%d body=%s", target, response.Code, response.Body)
		}
	}
}

func TestWorkflowSnapshotUsesSessionPinnedVersion(t *testing.T) {
	svc, handler := testAPI(t)
	state, err := svc.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	definition, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	var changed workflow.Definition
	if err := json.Unmarshal(definition, &changed); err != nil {
		t.Fatal(err)
	}
	changed.Steps[0] = "Published after this session"
	newDefinition, err := json.Marshal(changed)
	if err != nil {
		t.Fatal(err)
	}
	publication, err := svc.PublishWorkflow(context.Background(), newDefinition)
	if err != nil {
		t.Fatal(err)
	}
	if publication.Version == state.WorkflowVersion {
		t.Fatal("test workflow publication did not create a different version")
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/"+state.ID+"/workflow", nil)
	req.Host = "127.0.0.1"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	var got struct {
		WorkflowVersion string              `json:"workflow_version"`
		Definition      workflow.Definition `json:"definition"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.WorkflowVersion != state.WorkflowVersion || got.Definition.Steps[0] != "First change" {
		t.Fatalf("snapshot was not pinned: %+v", got)
	}
}

func TestRemoteSessionMutationAndRecoveryRoutes(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	database := filepath.Join(root, "state.db")
	service, err := core.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	definition, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PublishWorkflow(ctx, definition); err != nil {
		t.Fatal(err)
	}
	defaultWorkDir := filepath.Join(root, "server-default-work")
	if err := os.Mkdir(defaultWorkDir, 0700); err != nil {
		t.Fatal(err)
	}
	handler := NewWithWorkDir(service, defaultWorkDir)
	request := func(method, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		var payload io.Reader
		if body != "" {
			payload = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, target, payload)
		req.Host = "127.0.0.1"
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	if response := request(http.MethodGet, "/healthz", ""); response.Code != http.StatusOK {
		t.Fatalf("health status=%d body=%s", response.Code, response.Body)
	}
	if response := request(http.MethodPost, "/api/v1/workflows/validate", string(definition)); response.Code != http.StatusOK {
		t.Fatalf("workflow validation status=%d body=%s", response.Code, response.Body)
	}
	if response := request(http.MethodPost, "/api/v1/workflows/publish", string(definition)); response.Code != http.StatusOK {
		t.Fatalf("workflow publication status=%d body=%s", response.Code, response.Body)
	}

	created := request(http.MethodPost, "/api/v1/sessions", `{}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("default workdir creation status=%d body=%s", created.Code, created.Body)
	}
	var createdState session.Session
	if err := json.Unmarshal(created.Body.Bytes(), &createdState); err != nil || createdState.ID == "" {
		t.Fatalf("create response=%+v err=%v", createdState, err)
	}
	status := request(http.MethodGet, "/api/v1/sessions/"+createdState.ID, "")
	if status.Code != http.StatusOK {
		t.Fatalf("status route=%d body=%s", status.Code, status.Body)
	}
	message := request(http.MethodPost, "/api/v1/sessions/"+createdState.ID+"/messages", `{"revision":0,"text":"remote request"}`)
	if message.Code != http.StatusOK {
		t.Fatalf("message route=%d body=%s", message.Code, message.Body)
	}
	step := request(http.MethodPost, "/api/v1/sessions/"+createdState.ID+"/step", `{"revision":1}`)
	if step.Code != http.StatusOK {
		t.Fatalf("step route=%d body=%s", step.Code, step.Body)
	}

	store, err := session.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	createPending := func(workDir, action string) session.Session {
		t.Helper()
		if err := os.Mkdir(workDir, 0700); err != nil {
			t.Fatal(err)
		}
		state, err := service.Create(ctx, workDir)
		if err != nil {
			t.Fatal(err)
		}
		advance, err := store.Claim(ctx, state.ID, state.Revision)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := advance.Action(ctx, action); err != nil {
			_ = advance.Close()
			t.Fatal(err)
		}
		pending, err := advance.Commit(ctx, "pending_confirmation", nil, []session.Event{{Type: "action_pending_confirmation", NodeID: action, Step: 1}})
		_ = advance.Close()
		if err != nil {
			t.Fatal(err)
		}
		return pending
	}
	confirmPending := createPending(filepath.Join(root, "confirm-work"), "command:confirm")
	failure := request(http.MethodGet, "/api/v1/sessions/"+confirmPending.ID+"/failure", "")
	if failure.Code != http.StatusOK || !strings.Contains(failure.Body.String(), "pending_confirmation") {
		t.Fatalf("failure details status=%d body=%s", failure.Code, failure.Body)
	}
	confirmBody := `{"revision":1,"action":"command:confirm","result":{"exit_code":0,"stdout":"verified","stderr":"","stdout_truncated":false,"stderr_truncated":false}}`
	confirmed := request(http.MethodPost, "/api/v1/sessions/"+confirmPending.ID+"/confirm", confirmBody)
	if confirmed.Code != http.StatusOK || !strings.Contains(confirmed.Body.String(), `"status":"ready"`) {
		t.Fatalf("confirm status=%d body=%s", confirmed.Code, confirmed.Body)
	}
	duplicate := request(http.MethodPost, "/api/v1/sessions/"+confirmPending.ID+"/confirm", confirmBody)
	if duplicate.Code != http.StatusConflict {
		t.Fatalf("duplicate confirm status=%d body=%s", duplicate.Code, duplicate.Body)
	}

	retryWorkDir := filepath.Join(root, "retry-work")
	retryPending := createPending(retryWorkDir, "command:retry")
	retried := request(http.MethodPost, "/api/v1/sessions/"+retryPending.ID+"/retry", `{"revision":1,"action":"command:retry"}`)
	if retried.Code != http.StatusOK || !strings.Contains(retried.Body.String(), `"status":"ready"`) {
		t.Fatalf("retry status=%d body=%s", retried.Code, retried.Body)
	}
}

func TestActiveWorkflowReturnsCurrentDefinitionAndVersion(t *testing.T) {
	svc, handler := testAPI(t)
	request := func() struct {
		WorkflowVersion string              `json:"workflow_version"`
		Definition      workflow.Definition `json:"definition"`
	} {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/workflows/active", nil)
		req.Host = "127.0.0.1"
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", response.Code, response.Body)
		}
		var got struct {
			WorkflowVersion string              `json:"workflow_version"`
			Definition      workflow.Definition `json:"definition"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := request()
	if first.WorkflowVersion == "" || first.Definition.Version != "" || first.Definition.Steps[0] != "First change" {
		t.Fatalf("active workflow response = %+v", first)
	}

	definition, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	var changed workflow.Definition
	if err := json.Unmarshal(definition, &changed); err != nil {
		t.Fatal(err)
	}
	changed.Steps[0] = "new active definition"
	updated, err := json.Marshal(changed)
	if err != nil {
		t.Fatal(err)
	}
	publication, err := svc.PublishWorkflow(context.Background(), updated)
	if err != nil {
		t.Fatal(err)
	}
	second := request()
	if second.WorkflowVersion != publication.Version || second.Definition.Steps[0] != "new active definition" {
		t.Fatalf("active workflow was not refreshed: publication=%+v response=%+v", publication, second)
	}
}

func TestRuntimeConfigRouteReturnsOnlySafeServerSettings(t *testing.T) {
	config := RuntimeConfig{Values: map[string]RuntimeSettingValue{
		"workdir":          {Value: "/srv/jig/work", Source: "JIG_WORKDIR"},
		"model":            {Value: "local-model", Source: "argument"},
		"model-base-url":   {Value: "https://example.test/v1?token=private-query", Source: "argument"},
		"model-timeout-ms": {Value: "30000", Source: "default"},
		"api-key-env":      {Value: "JIG_MODEL_KEY", Source: "JIG_API_KEY_ENV"},
		"listen":           {Value: "127.0.0.1:8080", Source: "default"},
		"db":               {Value: "/srv/jig/private.db", Source: "argument"},
		"credential":       {Value: "private-key", Source: "argument"},
	}}
	handler := NewWithRuntimeConfig(nil, "/srv/jig/work", config)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/runtime/config", nil)
	request.Host = "127.0.0.1"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, secret := range []string{"private-key", "private-query", "private.db", "credential"} {
		if strings.Contains(body, secret) {
			t.Errorf("runtime response leaked %q: %s", secret, body)
		}
	}
	var got RuntimeConfig
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Values["workdir"] != (RuntimeSettingValue{Value: "/srv/jig/work", Source: "JIG_WORKDIR"}) ||
		got.Values["model"] != (RuntimeSettingValue{Value: "local-model", Source: "argument"}) ||
		got.Values["api-key-env"] != (RuntimeSettingValue{Value: "JIG_MODEL_KEY", Source: "JIG_API_KEY_ENV"}) ||
		got.Values["model-base-url"] != (RuntimeSettingValue{Value: "", Source: "unknown"}) {
		t.Fatalf("safe runtime config=%+v", got)
	}
	if _, exists := got.Values["db"]; exists {
		t.Fatal("database path was returned")
	}

	request = httptest.NewRequest(http.MethodPost, "/api/v1/runtime/config", nil)
	request.Host = "127.0.0.1"
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "invalid_request") {
		t.Fatalf("POST status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestSSEIncludesTransientOutputWithoutAdvancingPersistentCursor(t *testing.T) {
	ctx := context.Background()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	agent := func(agentCtx context.Context, input workflow.AgentInput) (string, error) {
		if input.NodeID == "plan" {
			once.Do(func() {
				if input.EmitOutput != nil {
					input.EmitOutput("streaming response")
				}
				close(entered)
			})
			select {
			case <-release:
			case <-agentCtx.Done():
				return "", agentCtx.Err()
			}
		}
		return "complete response", nil
	}
	svc, err := core.OpenWithAgent(ctx, filepath.Join(t.TempDir(), "state.db"), agent)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	definition, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishWorkflow(ctx, definition); err != nil {
		t.Fatal(err)
	}
	state, err := svc.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(New(svc))
	defer server.Close()
	streamCtx, cancelStream := context.WithTimeout(ctx, 5*time.Second)
	defer cancelStream()
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, server.URL+"/api/v1/sessions/"+state.ID+"/events/stream?after=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("status=%d body=%s", response.StatusCode, body)
	}
	advanced := make(chan error, 1)
	advanceDone := make(chan struct{})
	advanceCtx, cancelAdvance := context.WithCancel(ctx)
	go func() {
		_, err := svc.Advance(advanceCtx, state.ID, state.Revision)
		advanced <- err
		close(advanceDone)
	}()
	defer func() {
		cancelAdvance()
		select {
		case <-advanceDone:
		case <-time.After(5 * time.Second):
			t.Error("advance goroutine did not stop during cleanup")
		}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("advance did not reach model")
	}
	reader := bufio.NewReader(response.Body)
	var frame []string
	for {
		line, readErr := reader.ReadString('\n')
		if readErr != nil {
			t.Fatalf("read SSE frame: %v", readErr)
		}
		if line == "\n" || line == "\r\n" {
			if len(frame) > 0 && strings.Contains(strings.Join(frame, ""), "event: transient") {
				break
			}
			frame = nil
			continue
		}
		frame = append(frame, line)
	}
	if strings.Contains(strings.Join(frame, ""), "id:") {
		t.Fatalf("transient SSE frame unexpectedly has a persistent id: %q", frame)
	}
	var output core.OutputFrame
	for _, line := range frame {
		if strings.HasPrefix(line, "data: ") {
			if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data: "))), &output); err != nil {
				t.Fatal(err)
			}
		}
	}
	if output.Kind != "output_delta" || output.OperationID == "" || output.NodeID != "plan" || output.Text != "streaming response" {
		t.Fatalf("unexpected transient output: %+v", output)
	}
	select {
	case err := <-advanced:
		t.Fatalf("advance completed before releasing model: %v", err)
	default:
	}
	close(release)
	select {
	case err := <-advanced:
		if err != nil {
			t.Fatalf("advance: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("advance did not complete")
	}
	_, events, cursor, err := svc.ReadEventBatch(ctx, state.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cursor == 0 || len(events) < 2 {
		t.Fatalf("expected committed event batch, cursor=%d events=%+v", cursor, events)
	}
}

func TestUnknownRouteAndMethodUseJSONErrors(t *testing.T) {
	_, handler := testAPI(t)
	for _, tc := range []struct {
		method, path string
		status       int
		code         string
	}{{http.MethodGet, "/missing", 404, "not_found"}, {http.MethodPut, "/healthz", 400, "invalid_request"}} {
		response := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Host = "127.0.0.1"
		handler.ServeHTTP(response, req)
		if response.Code != tc.status || !strings.Contains(response.Header().Get("Content-Type"), "application/json") || !strings.Contains(response.Body.String(), `"code":"`+tc.code+`"`) {
			t.Fatalf("%s %s: %d %s %s", tc.method, tc.path, response.Code, response.Header(), response.Body)
		}
	}
}

func TestMalformedRequestHasStableError(t *testing.T) {
	_, handler := testAPI(t)
	response := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions", strings.NewReader(`{"unexpected":true}`))
	req.Host = "127.0.0.1"
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
}

func TestMutationRequiresExplicitRevision(t *testing.T) {
	_, handler := testAPI(t)
	response := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/example/messages", strings.NewReader(`{"text":"hello"}`))
	req.Host = "127.0.0.1"
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
}

func TestCrossSiteAndNonLoopbackHostAreRejected(t *testing.T) {
	_, handler := testAPI(t)
	for _, tc := range []struct{ host, origin string }{{"127.0.0.1", "http://evil.example"}, {"evil.example", ""}} {
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
			t.Fatalf("host=%q origin=%q status=%d body=%s", tc.host, tc.origin, response.Code, response.Body)
		}
	}
}

func TestBodyRequiresJSONContentType(t *testing.T) {
	_, handler := testAPI(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions", strings.NewReader(`{}`))
	req.Host = "localhost"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
}

func TestBodyMustBeTopLevelObject(t *testing.T) {
	_, handler := testAPI(t)
	for _, body := range []string{"null", "[]", `"text"`, "0"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions", strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
			t.Fatalf("body=%q status=%d response=%s", body, response.Code, response.Body)
		}
	}
}

func TestFailedStateDoesNotClassifyUnrelatedInternalErrorAsExecutionFailure(t *testing.T) {
	recorder := httptest.NewRecorder()
	api := &API{}
	api.fail(recorder, session.Session{ID: "s", Status: "failed"}, errors.New("storage unavailable"))
	if recorder.Code != http.StatusInternalServerError || !strings.Contains(recorder.Body.String(), `"code":"internal_error"`) {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body)
	}
	recorder = httptest.NewRecorder()
	api.fail(recorder, session.Session{ID: "s", Status: "failed"}, core.ErrExecutionFailed)
	if recorder.Code != http.StatusUnprocessableEntity || !strings.Contains(recorder.Body.String(), `"code":"execution_error"`) {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body)
	}
}
