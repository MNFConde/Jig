package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jig"
	"jig/session"
)

func testAPI(t *testing.T) (*jig.Service, http.Handler) {
	t.Helper()
	ctx := context.Background()
	svc, err := jig.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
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
	api.fail(recorder, session.Session{ID: "s", Status: "failed"}, jig.ErrExecutionFailed)
	if recorder.Code != http.StatusUnprocessableEntity || !strings.Contains(recorder.Body.String(), `"code":"execution_error"`) {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body)
	}
}
