package crush

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestUsageReadsExactSessionCounters(t *testing.T) {
	var calls int
	client := New(clientTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != http.MethodGet || req.URL.Path != "/v1/workspaces/workspace-1/sessions/session-1" {
			t.Fatalf("request = %s %s", req.Method, req.URL.Path)
		}
		if req.Body != nil {
			t.Fatal("GET request unexpectedly has a body")
		}
		return jsonResponse(http.StatusOK, map[string]any{
			"id":                "session-1",
			"prompt_tokens":     1234,
			"completion_tokens": 567,
		}), nil
	}))

	input, output, ok := client.Usage(t.Context(), "workspace-1", "session-1")
	if input != 1234 || output != 567 || !ok || calls != 1 {
		t.Fatalf("Usage() = %d, %d, %t; calls = %d", input, output, ok, calls)
	}
}

func TestUsageAcceptsReportedZeroCounters(t *testing.T) {
	client := New(clientTransport(func(*http.Request) (*http.Response, error) {
		return testResponse(http.StatusOK, `{"id":"s","prompt_tokens":0,"completion_tokens":0}`), nil
	}))

	input, output, ok := client.Usage(t.Context(), "w", "s")
	if input != 0 || output != 0 || !ok {
		t.Fatalf("Usage() = %d, %d, %t", input, output, ok)
	}
}

func TestUsageReturnsUnknownForEstimatedOrIncompleteCounters(t *testing.T) {
	for _, tt := range []struct {
		name string
		body string
	}{
		{name: "estimated", body: `{"id":"s","prompt_tokens":100,"completion_tokens":20,"estimated_usage":true}`},
		{name: "missing prompt", body: `{"id":"s","completion_tokens":20}`},
		{name: "missing completion", body: `{"id":"s","prompt_tokens":100}`},
		{name: "negative prompt", body: `{"id":"s","prompt_tokens":-1,"completion_tokens":20}`},
		{name: "negative completion", body: `{"id":"s","prompt_tokens":100,"completion_tokens":-1}`},
		{name: "wrong session", body: `{"id":"other","prompt_tokens":100,"completion_tokens":20}`},
		{name: "malformed response", body: `{`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := New(clientTransport(func(*http.Request) (*http.Response, error) {
				return testResponse(http.StatusOK, tt.body), nil
			}))

			input, output, ok := client.Usage(t.Context(), "w", "s")
			if input != 0 || output != 0 || ok {
				t.Fatalf("Usage() = %d, %d, %t", input, output, ok)
			}
		})
	}
}

func TestUsageReturnsUnknownOnHTTPAndTransportFailures(t *testing.T) {
	for _, tt := range []struct {
		name string
		call func(*http.Request) (*http.Response, error)
	}{
		{
			name: "not found",
			call: func(*http.Request) (*http.Response, error) {
				return testResponse(http.StatusNotFound, "private error"), nil
			},
		},
		{
			name: "redirect",
			call: func(*http.Request) (*http.Response, error) {
				return testResponse(http.StatusFound, "private redirect"), nil
			},
		},
		{
			name: "transport error",
			call: func(*http.Request) (*http.Response, error) {
				return nil, errors.New("private transport error")
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := New(clientTransport(tt.call))
			input, output, ok := client.Usage(t.Context(), "w", "s")
			if input != 0 || output != 0 || ok {
				t.Fatalf("Usage() = %d, %d, %t", input, output, ok)
			}
		})
	}
}

func TestUsageRejectsInvalidInputsWithoutRequest(t *testing.T) {
	calls := 0
	client := New(clientTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return jsonResponse(http.StatusOK, map[string]any{
			"id":                "s",
			"prompt_tokens":     1,
			"completion_tokens": 1,
		}), nil
	}))

	for _, tt := range []struct {
		workspace string
		session   string
	}{
		{workspace: "..", session: "s"},
		{workspace: "w", session: "../s"},
		{workspace: "w", session: "s"},
	} {
		ctx := t.Context()
		if tt.session == "s" {
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(ctx)
			cancel()
		}
		input, output, ok := client.Usage(ctx, tt.workspace, tt.session)
		if input != 0 || output != 0 || ok {
			t.Fatalf("Usage(%q, %q) = %d, %d, %t", tt.workspace, tt.session, input, output, ok)
		}
	}
	if calls != 0 {
		t.Fatalf("requests = %d, want none", calls)
	}
}
