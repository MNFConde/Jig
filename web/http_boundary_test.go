package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jig/core"
	"jig/session"
)

func webAPIRequest(handler http.Handler, method, target string, body []byte, contentType string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, bytes.NewReader(body))
	request.Host = "localhost"
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func assertWebAPIError(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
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

func TestAPIFailureMappingPreservesSessionAndHidesInternalDetails(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "invalid request", err: session.ErrInvalid, status: http.StatusBadRequest, code: "invalid_request"},
		{name: "not found", err: session.ErrNotFound, status: http.StatusNotFound, code: "not_found"},
		{name: "revision conflict", err: session.ErrConflict, status: http.StatusConflict, code: "conflict"},
		{name: "pending action", err: session.ErrPending, status: http.StatusConflict, code: "pending_confirmation"},
		{name: "invalid plan", err: core.ErrInvalidPlan, status: http.StatusUnprocessableEntity, code: "invalid_plan"},
		{name: "execution failure", err: core.ErrExecutionFailed, status: http.StatusUnprocessableEntity, code: "execution_error"},
		{name: "internal failure", err: errors.New("private database detail"), status: http.StatusInternalServerError, code: "internal_error"},
	}
	state := session.Session{ID: "session-id", Revision: 7, CheckpointID: "checkpoint-id", WorkflowVersion: "workflow-version", Status: "failed"}
	api := &API{}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			api.fail(response, state, tc.err)
			var got struct {
				Error   apiError       `json:"error"`
				Session *sessionResult `json:"session"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if response.Code != tc.status || got.Error.Code != tc.code {
				t.Fatalf("status=%d error=%+v, want status=%d code=%q", response.Code, got.Error, tc.status, tc.code)
			}
			if got.Session == nil || got.Session.SessionID != state.ID || got.Session.Revision != state.Revision || got.Session.CheckpointID != state.CheckpointID || got.Session.WorkflowVersion != state.WorkflowVersion || got.Session.Status != state.Status {
				t.Fatalf("failure response lost session snapshot: %+v", got.Session)
			}
			if tc.code == "internal_error" && got.Error.Message != "internal server error" {
				t.Fatalf("internal detail leaked in message: %q", got.Error.Message)
			}
		})
	}
}

func TestRequestBodyRejectsTrailingJSONWrongCharsetAndOversize(t *testing.T) {
	_, handler := testAPI(t)
	for _, tc := range []struct {
		name, body, contentType string
	}{
		{name: "trailing JSON value", body: `{} {}`, contentType: "application/json"},
		{name: "non UTF-8 charset", body: `{}`, contentType: "application/json; charset=latin-1"},
		{name: "body too large", body: strings.Repeat(" ", maxRequestBody+1), contentType: "application/json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := webAPIRequest(handler, http.MethodPost, "/api/v1/sessions", []byte(tc.body), tc.contentType)
			assertWebAPIError(t, response, http.StatusBadRequest, "invalid_request")
		})
	}
}
