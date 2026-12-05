package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"jig/core"
	"jig/modeladapter"
	"jig/session"
	"jig/web"
	"jig/workflow"
)

type webBoundarySession struct {
	SessionID       string `json:"session_id"`
	Revision        int64  `json:"revision"`
	CheckpointID    string `json:"checkpoint_id"`
	WorkflowVersion string `json:"workflow_version"`
	Status          string `json:"status"`
}

func newWebBoundaryService(t *testing.T) (*core.Service, http.Handler) {
	t.Helper()
	ctx := t.Context()
	svc, err := core.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	definition, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishWorkflow(ctx, definition); err != nil {
		t.Fatal(err)
	}
	return svc, web.New(svc)
}

func webBoundaryRequest(handler http.Handler, method, target string, body []byte, contentType string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, bytes.NewReader(body))
	request.Host = "localhost"
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func assertWebBoundaryError(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var got struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode error response: %v; body=%s", err, response.Body)
	}
	if response.Code != status || got.Error.Code != code {
		t.Fatalf("status=%d code=%q, want status=%d code=%q; body=%s", response.Code, got.Error.Code, status, code, response.Body)
	}
}

func TestWorkflowRoutesValidatePublishAndKeepActiveVersionOnFailure(t *testing.T) {
	svc, handler := newWebBoundaryService(t)
	before, err := svc.Create(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	definition, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}

	validated := webBoundaryRequest(handler, http.MethodPost, "/api/v1/workflows/validate", definition, "application/json")
	var result core.Publication
	if err := json.Unmarshal(validated.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if validated.Code != http.StatusOK || result.Status != "validated" || result.Version != before.WorkflowVersion {
		t.Fatalf("validate response status=%d result=%+v", validated.Code, result)
	}

	published := webBoundaryRequest(handler, http.MethodPost, "/api/v1/workflows/publish", definition, "application/json")
	result = core.Publication{}
	if err := json.Unmarshal(published.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if published.Code != http.StatusOK || result.Status != "published" || result.Version != before.WorkflowVersion {
		t.Fatalf("publish response status=%d result=%+v", published.Code, result)
	}

	rejected := webBoundaryRequest(handler, http.MethodPost, "/api/v1/workflows/publish", []byte(`{"schema_version":999}`), "application/json")
	assertWebBoundaryError(t, rejected, http.StatusBadRequest, "invalid_request")
	after, err := svc.Create(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if after.WorkflowVersion != before.WorkflowVersion {
		t.Fatalf("rejected publish changed active version from %q to %q", before.WorkflowVersion, after.WorkflowVersion)
	}
}

func TestSessionRoutesExposeStatusNotFoundConflictAndRevisionErrors(t *testing.T) {
	_, handler := newWebBoundaryService(t)
	workDir := t.TempDir()
	created := webBoundaryRequest(handler, http.MethodPost, "/api/v1/sessions", []byte(fmt.Sprintf(`{"workdir":%q}`, workDir)), "application/json")
	if created.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body)
	}
	var state webBoundarySession
	if err := json.Unmarshal(created.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}

	health := webBoundaryRequest(handler, http.MethodGet, "/healthz", nil, "")
	var healthBody struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(health.Body.Bytes(), &healthBody); err != nil || health.Code != http.StatusOK || healthBody.Status != "ok" {
		t.Fatalf("health response status=%d body=%+v err=%v", health.Code, healthBody, err)
	}

	status := webBoundaryRequest(handler, http.MethodGet, "/api/v1/sessions/"+state.SessionID, nil, "")
	var statusBody webBoundarySession
	if err := json.Unmarshal(status.Body.Bytes(), &statusBody); err != nil || status.Code != http.StatusOK || statusBody.SessionID != state.SessionID || statusBody.Status != "ready" || statusBody.Revision != 0 {
		t.Fatalf("status response=%+v statusCode=%d err=%v", statusBody, status.Code, err)
	}
	missing := webBoundaryRequest(handler, http.MethodGet, "/api/v1/sessions/"+strings.Repeat("0", 32), nil, "")
	assertWebBoundaryError(t, missing, http.StatusNotFound, "not_found")

	first := webBoundaryRequest(handler, http.MethodPost, "/api/v1/sessions/"+state.SessionID+"/messages", []byte(`{"revision":0,"text":"hello"}`), "application/json")
	var appended webBoundarySession
	if err := json.Unmarshal(first.Body.Bytes(), &appended); err != nil || first.Code != http.StatusOK || appended.Revision != 1 {
		t.Fatalf("append response=%+v status=%d err=%v", appended, first.Code, err)
	}
	stale := webBoundaryRequest(handler, http.MethodPost, "/api/v1/sessions/"+state.SessionID+"/messages", []byte(`{"revision":0,"text":"stale"}`), "application/json")
	assertWebBoundaryError(t, stale, http.StatusConflict, "conflict")

	for _, route := range []struct {
		name, suffix, body string
	}{
		{name: "step", suffix: "step", body: `{}`},
		{name: "confirm", suffix: "confirm", body: `{"action":"1:test","result":{}}`},
		{name: "retry", suffix: "retry", body: `{}`},
	} {
		t.Run(route.name+" requires revision", func(t *testing.T) {
			response := webBoundaryRequest(handler, http.MethodPost, "/api/v1/sessions/"+state.SessionID+"/"+route.suffix, []byte(route.body), "application/json")
			assertWebBoundaryError(t, response, http.StatusBadRequest, "invalid_request")
		})
	}
}

func TestHTTPModelFailureCanBeQueriedAndRetried(t *testing.T) {
	ctx := t.Context()
	var failPlan atomic.Bool
	failPlan.Store(true)
	agent := func(ctx context.Context, input workflow.AgentInput) (string, error) {
		if input.NodeID == "plan" && failPlan.CompareAndSwap(true, false) {
			return "", fmt.Errorf("injected timeout: %w", modeladapter.ErrModelTimeout)
		}
		return workflow.FixedAgent(ctx, input)
	}
	svc, err := core.OpenWithAgent(ctx, filepath.Join(t.TempDir(), "state.db"), agent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	definition, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishWorkflow(ctx, definition); err != nil {
		t.Fatal(err)
	}
	handler := web.New(svc)
	state, err := svc.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	failed := webBoundaryRequest(handler, http.MethodPost, "/api/v1/sessions/"+state.ID+"/step", []byte(`{"revision":0}`), "application/json")
	var failedBody struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Session webBoundarySession `json:"session"`
	}
	if err := json.Unmarshal(failed.Body.Bytes(), &failedBody); err != nil {
		t.Fatal(err)
	}
	if failed.Code != http.StatusUnprocessableEntity || failedBody.Error.Code != "execution_error" || failedBody.Session.Status != "failed" || failedBody.Session.Revision != 1 {
		t.Fatalf("step failure status=%d body=%+v", failed.Code, failedBody)
	}

	failure := webBoundaryRequest(handler, http.MethodGet, "/api/v1/sessions/"+state.ID+"/failure", nil, "")
	var failureBody struct {
		Session  webBoundarySession `json:"session"`
		Events   []session.Event    `json:"events"`
		Recovery []string           `json:"recovery"`
	}
	if err := json.Unmarshal(failure.Body.Bytes(), &failureBody); err != nil {
		t.Fatal(err)
	}
	if failure.Code != http.StatusOK || failureBody.Session.Status != "failed" || len(failureBody.Events) == 0 || !strings.Contains(string(failureBody.Events[0].Data), "model_timeout") || !slices.Contains(failureBody.Recovery, "retry") {
		t.Fatalf("failure query status=%d body=%+v", failure.Code, failureBody)
	}

	retried := webBoundaryRequest(handler, http.MethodPost, "/api/v1/sessions/"+state.ID+"/retry", []byte(`{"revision":1}`), "application/json")
	var retryBody webBoundarySession
	if err := json.Unmarshal(retried.Body.Bytes(), &retryBody); err != nil || retried.Code != http.StatusOK || retryBody.Status != "ready" || retryBody.Revision != 2 {
		t.Fatalf("retry response status=%d body=%+v err=%v", retried.Code, retryBody, err)
	}
}

func TestSSECursorErrorsAndLastEventIDPrecedence(t *testing.T) {
	svc, handler := newWebBoundaryService(t)
	state, err := svc.Create(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, target, lastEventID string
		status                    int
		code                      string
	}{
		{name: "invalid events cursor", target: "/api/v1/sessions/" + state.ID + "/events?after=nope", status: http.StatusBadRequest, code: "invalid_request"},
		{name: "negative stream cursor", target: "/api/v1/sessions/" + state.ID + "/events/stream?after=-1", status: http.StatusBadRequest, code: "invalid_request"},
		{name: "invalid last event id", target: "/api/v1/sessions/" + state.ID + "/events/stream?after=0", lastEventID: "nope", status: http.StatusBadRequest, code: "invalid_request"},
		{name: "missing session", target: "/api/v1/sessions/" + strings.Repeat("0", 32) + "/events/stream?after=0", status: http.StatusNotFound, code: "not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, tc.target, nil)
			request.Host = "localhost"
			if tc.lastEventID != "" {
				request.Header.Set("Last-Event-ID", tc.lastEventID)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			assertWebBoundaryError(t, response, tc.status, tc.code)
		})
	}

	ctx, cancel := context.WithCancel(t.Context())
	request := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/"+state.ID+"/events/stream?after=99", nil).WithContext(ctx)
	request.Host = "localhost"
	request.Header.Set("Last-Event-ID", "0")
	recorder := httptest.NewRecorder()
	writer := &webBoundaryCancelOnFirstFlush{ResponseRecorder: recorder, cancel: cancel}
	handler.ServeHTTP(writer, request)
	if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != "text/event-stream" || !strings.Contains(recorder.Body.String(), "id: 1\n") {
		t.Fatalf("Last-Event-ID did not override after: status=%d headers=%v body=%q", recorder.Code, recorder.Header(), recorder.Body.String())
	}
}

type webBoundaryCancelOnFirstFlush struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
	once   sync.Once
}

func (w *webBoundaryCancelOnFirstFlush) Flush() {
	w.ResponseRecorder.Flush()
	w.once.Do(w.cancel)
}
