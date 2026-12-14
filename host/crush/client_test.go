package crush

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

type clientTransport func(*http.Request) (*http.Response, error)

func (f clientTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestPrepareChecksCapabilityBeforeOpeningWorkspace(t *testing.T) {
	var calls []string
	tr := clientTransport(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.Method+" "+req.URL.Path)
		return testResponse(http.StatusNotFound, "private server error"), nil
	})

	client := New(tr)
	workspace, session, err := client.Prepare(t.Context(), filepath.Join(t.TempDir(), "missing"))
	if err != ErrCapability || workspace != "" || session != "" {
		t.Fatalf("Prepare() = %q, %q, %v", workspace, session, err)
	}
	if len(calls) != 1 || calls[0] != "GET /v1/jig/text-only" {
		t.Fatalf("requests = %v, want only the capability request", calls)
	}
}

func TestPrepareOpensVerifiedPathAndCreatesSession(t *testing.T) {
	dir, resolveErr := filepath.EvalSymlinks(t.TempDir())
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	var clientID string
	var calls []string
	tr := clientTransport(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.Method+" "+req.URL.Path)
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/jig/text-only":
			return testResponse(http.StatusNoContent, ""), nil
		case "POST /v1/workspaces":
			var body struct {
				Path           string `json:"path"`
				ClientID       string `json:"client_id"`
				PermissionMode string `json:"permission_mode"`
			}
			decodeRequest(t, req, &body)
			clientID = body.ClientID
			if body.Path != dir || body.PermissionMode != "normal" {
				t.Fatalf("workspace body = %+v", body)
			}
			if _, err := url.ParseRequestURI("/v1/clients/" + clientID); err != nil {
				t.Fatalf("client_id is not path safe: %q", clientID)
			}
			return jsonResponse(http.StatusOK, map[string]string{"id": "workspace-1", "path": dir}), nil
		case "POST /v1/workspaces/workspace-1/sessions":
			var body map[string]string
			decodeRequest(t, req, &body)
			if body["title"] == "" {
				t.Fatal("session title is empty")
			}
			return jsonResponse(http.StatusOK, map[string]string{"id": "session-1"}), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
			return nil, nil
		}
	})

	workspace, session, err := New(tr).Prepare(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if workspace != "workspace-1" || session != "session-1" || clientID == "" {
		t.Fatalf("Prepare() = %q, %q; client_id empty=%t", workspace, session, clientID == "")
	}
	want := []string{"GET /v1/jig/text-only", "POST /v1/workspaces", "POST /v1/workspaces/workspace-1/sessions"}
	if len(calls) != len(want) {
		t.Fatalf("requests = %v", calls)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("requests = %v, want %v", calls, want)
		}
	}
}

func TestPrepareRejectsMismatchedWorkspacePathBeforeSessionCreation(t *testing.T) {
	dir, resolveErr := filepath.EvalSymlinks(t.TempDir())
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	calls := 0
	tr := clientTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		switch req.URL.Path {
		case "/v1/jig/text-only":
			return testResponse(http.StatusNoContent, ""), nil
		case "/v1/workspaces":
			return jsonResponse(http.StatusOK, map[string]string{"id": "workspace-1", "path": filepath.Dir(dir)}), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL)
			return nil, nil
		}
	})

	_, _, err := New(tr).Prepare(t.Context(), dir)
	if err != ErrWorkspacePath || calls != 2 {
		t.Fatalf("Prepare() error = %v, calls = %d", err, calls)
	}
}

func TestRunSubscribesInitializesAndUsesOnlyTextEndpoint(t *testing.T) {
	dir, resolveErr := filepath.EvalSymlinks(t.TempDir())
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	var clientID string
	var calls []string
	const workspace = "workspace-1"
	const session = "session-1"
	const run = "jig-text-v1-attempt-1"
	const answer = "verified answer"
	const prompt = "write only a response"
	events := runCompleteFrame(session, run, "message-1", answer, "", false)
	messageBody := persistedMessages(t, persistedMessage("message-1", "assistant", answer))
	tr := clientTransport(func(req *http.Request) (*http.Response, error) {
		call := req.Method + " " + req.URL.Path
		calls = append(calls, call)
		switch call {
		case "GET /v1/jig/text-only":
			return testResponse(http.StatusNoContent, ""), nil
		case "POST /v1/workspaces":
			var body struct {
				ClientID string `json:"client_id"`
			}
			decodeRequest(t, req, &body)
			clientID = body.ClientID
			return jsonResponse(http.StatusOK, map[string]string{"id": workspace, "path": dir}), nil
		case "POST /v1/workspaces/workspace-1/sessions":
			return jsonResponse(http.StatusOK, map[string]string{"id": session}), nil
		case "GET /v1/workspaces/workspace-1/events":
			if req.URL.Query().Get("client_id") != clientID || req.Header.Get("Accept") != "text/event-stream" {
				t.Fatalf("event subscription missing client identity or accept header: %v", req)
			}
			return testResponse(http.StatusOK, events), nil
		case "GET /v1/workspaces/workspace-1/agent":
			return jsonResponse(http.StatusOK, map[string]bool{"is_ready": false}), nil
		case "POST /v1/workspaces/workspace-1/agent/init":
			var body map[string]bool
			decodeRequest(t, req, &body)
			if body["interactive"] {
				t.Fatal("headless host initialized an interactive agent")
			}
			return testResponse(http.StatusOK, ""), nil
		case "POST /v1/workspaces/workspace-1/jig/text-only":
			var body struct {
				SessionID string `json:"session_id"`
				RunID     string `json:"run_id"`
				Prompt    string `json:"prompt"`
			}
			decodeRequest(t, req, &body)
			if body.SessionID != session || body.RunID != run || body.Prompt != prompt {
				t.Fatalf("text-only body = %+v", body)
			}
			return testResponse(http.StatusAccepted, ""), nil
		case "GET /v1/workspaces/workspace-1/sessions/session-1/messages":
			return testResponse(http.StatusOK, string(messageBody)), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
			return nil, nil
		}
	})
	client := New(tr)
	gotWorkspace, gotSession, err := client.Prepare(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.Run(t.Context(), gotWorkspace, gotSession, run, prompt)
	if err != nil || got != answer {
		t.Fatalf("Run() = %q, %v", got, err)
	}
	want := []string{
		"GET /v1/jig/text-only",
		"POST /v1/workspaces",
		"POST /v1/workspaces/workspace-1/sessions",
		"GET /v1/workspaces/workspace-1/events",
		"GET /v1/workspaces/workspace-1/agent",
		"POST /v1/workspaces/workspace-1/agent/init",
		"POST /v1/workspaces/workspace-1/jig/text-only",
		"GET /v1/workspaces/workspace-1/sessions/session-1/messages",
	}
	if len(calls) != len(want) {
		t.Fatalf("requests = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("requests = %v, want %v", calls, want)
		}
	}
}

func TestRunRejectsNonTextRunIDsWithoutSendingRequests(t *testing.T) {
	dir, resolveErr := filepath.EvalSymlinks(t.TempDir())
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	calls := 0
	tr := clientTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		switch req.URL.Path {
		case "/v1/jig/text-only":
			return testResponse(http.StatusNoContent, ""), nil
		case "/v1/workspaces":
			return jsonResponse(http.StatusOK, map[string]string{"id": "workspace-1", "path": dir}), nil
		case "/v1/workspaces/workspace-1/sessions":
			return jsonResponse(http.StatusOK, map[string]string{"id": "session-1"}), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL)
			return nil, nil
		}
	})
	client := New(tr)
	workspace, session, err := client.Prepare(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	before := calls
	if _, err := client.Run(t.Context(), workspace, session, "ordinary-run-id", "prompt"); err != ErrUnconfirmed {
		t.Fatalf("Run() error = %v", err)
	}
	if calls != before {
		t.Fatalf("invalid run ID caused requests: before=%d after=%d", before, calls)
	}
}

func TestRunRejectsSecondSubmissionAfterStreamDisconnect(t *testing.T) {
	dir, resolveErr := filepath.EvalSymlinks(t.TempDir())
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	var calls []string
	tr := clientTransport(func(req *http.Request) (*http.Response, error) {
		call := req.Method + " " + req.URL.Path
		calls = append(calls, call)
		switch call {
		case "GET /v1/jig/text-only":
			return testResponse(http.StatusNoContent, ""), nil
		case "POST /v1/workspaces":
			return jsonResponse(http.StatusOK, map[string]string{"id": "workspace-1", "path": dir}), nil
		case "POST /v1/workspaces/workspace-1/sessions":
			return jsonResponse(http.StatusOK, map[string]string{"id": "session-1"}), nil
		case "GET /v1/workspaces/workspace-1/events":
			return testResponse(http.StatusOK, messageFrame()), nil
		case "GET /v1/workspaces/workspace-1/agent":
			return jsonResponse(http.StatusOK, map[string]bool{"is_ready": true}), nil
		case "POST /v1/workspaces/workspace-1/jig/text-only":
			return testResponse(http.StatusAccepted, ""), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL)
			return nil, nil
		}
	})
	client := New(tr)
	workspace, session, err := client.Prepare(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := client.Run(t.Context(), workspace, session, "jig-text-v1-attempt-1", "prompt"); err != ErrUnconfirmed {
		t.Fatalf("first Run() error = %v, want unconfirmed after disconnect", err)
	}
	before := len(calls)
	if _, err := client.Run(t.Context(), workspace, session, "jig-text-v1-attempt-2", "prompt"); err != ErrUnconfirmed {
		t.Fatalf("second Run() error = %v", err)
	}
	if len(calls) != before {
		t.Fatalf("second Run() sent requests: before=%d after=%d (%v)", before, len(calls), calls)
	}
}

func TestCancelIsBoundToPreparedSession(t *testing.T) {
	dir, resolveErr := filepath.EvalSymlinks(t.TempDir())
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	var calls []string
	tr := clientTransport(func(req *http.Request) (*http.Response, error) {
		call := req.Method + " " + req.URL.Path
		calls = append(calls, call)
		switch call {
		case "GET /v1/jig/text-only":
			return testResponse(http.StatusNoContent, ""), nil
		case "POST /v1/workspaces":
			return jsonResponse(http.StatusOK, map[string]string{"id": "workspace-1", "path": dir}), nil
		case "POST /v1/workspaces/workspace-1/sessions":
			return jsonResponse(http.StatusOK, map[string]string{"id": "session-1"}), nil
		case "POST /v1/workspaces/workspace-1/agent/sessions/session-1/cancel":
			body, err := io.ReadAll(req.Body)
			if err != nil || string(body) != "{}" {
				t.Fatalf("cancel body = %q, %v", body, err)
			}
			return testResponse(http.StatusOK, ""), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL)
			return nil, nil
		}
	})
	client := New(tr)
	workspace, session, err := client.Prepare(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Cancel(t.Context(), workspace, "other-session"); err != ErrClientState {
		t.Fatalf("Cancel(other session) error = %v", err)
	}
	if len(calls) != 3 {
		t.Fatalf("mismatched cancellation sent a request: %v", calls)
	}
	if err := client.Cancel(t.Context(), workspace, session); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareRejectsRedirectWithoutFollowingIt(t *testing.T) {
	calls := 0
	tr := clientTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{"http://example.invalid/collect"}},
			Body:       io.NopCloser(strings.NewReader("private response")),
		}, nil
	})
	_, _, err := New(tr).Prepare(t.Context(), t.TempDir())
	if err != ErrCapability || calls != 1 {
		t.Fatalf("Prepare() error = %v, calls = %d", err, calls)
	}
}

func testResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func jsonResponse(status int, body any) *http.Response {
	data, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	return testResponse(status, string(data))
}

func decodeRequest(t *testing.T, req *http.Request, out any) {
	t.Helper()
	data, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("decode request %s: %v", data, err)
	}
}
