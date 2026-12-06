package tui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jig/core"
	"jig/session"
	"jig/workflow"
)

func validateTestRuntimeModel(model *workflow.ModelConfig) (*workflow.ModelConfig, error) {
	if model == nil {
		return nil, nil
	}
	u, err := url.Parse(model.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || model.Model == "" || model.TimeoutMS < 0 || model.TimeoutMS > workflow.MaximumTimeoutMS {
		return nil, errors.New("invalid test model settings")
	}
	copy := *model
	return &copy, nil
}

func TestNewHTTPBackendValidatesAndNormalizesBaseURL(t *testing.T) {
	for _, input := range []string{
		"",
		"relative/path",
		"ftp://example.test",
		"http://user:pass@example.test",
		"http://example.test?token=x",
		"http://example.test/#fragment",
	} {
		if _, err := NewHTTPBackend(input); err == nil {
			t.Errorf("NewHTTPBackend(%q) succeeded, want an invalid URL error", input)
		}
	}
	backend, err := NewHTTPBackend("https://example.test/base///")
	if err != nil {
		t.Fatal(err)
	}
	if backend.BaseURL != "https://example.test/base" || backend.Client == nil || backend.Client.Timeout != 0 {
		t.Fatalf("backend = %+v", backend)
	}
}

func TestHTTPBackendWorkflowManagementUsesDefinitionPayload(t *testing.T) {
	const definition = `{"schema_version":1,"start":"plan"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/workflows/active":
			if r.Method != http.MethodGet {
				t.Errorf("active workflow method = %s", r.Method)
			}
			_, _ = io.WriteString(w, `{"workflow_version":"active-v1","definition":{"schema_version":1,"start":"plan"}}`)
		case "/api/v1/workflows/validate", "/api/v1/workflows/publish":
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("workflow request method/content type = %s/%q", r.Method, r.Header.Get("Content-Type"))
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read workflow request: %v", err)
			}
			var got map[string]any
			if err := json.Unmarshal(body, &got); err != nil {
				t.Errorf("workflow request body is not JSON: %v", err)
			}
			if !strings.Contains(string(body), `"schema_version":1`) || strings.Contains(string(body), "client-file-path") {
				t.Errorf("workflow request included unexpected data: %s", body)
			}
			status := "validated"
			if r.URL.Path == "/api/v1/workflows/publish" {
				status = "published"
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"workflow_version": "workflow-v1", "status": status})
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	backend, err := NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	active, err := backend.ActiveWorkflow(ctx)
	if err != nil || active.Version != "active-v1" || active.Start != "plan" {
		t.Fatalf("active workflow = %+v err=%v", active, err)
	}
	if _, err := backend.ValidateWorkflow(ctx, []byte(definition)); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.PublishWorkflow(ctx, []byte(definition)); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPBackendRuntimeSettingsKeepsServerAndClientScopesSeparate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/runtime/config" || r.ContentLength != 0 {
			t.Errorf("request method/path/content length = %s %q %d", r.Method, r.URL.Path, r.ContentLength)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"values":{"workdir":{"value":"/srv/work","source":"JIG_WORKDIR"},"model":{"value":"remote-model","source":"JIG_MODEL"},"api-key-env":{"value":"JIG_MODEL_KEY","source":"JIG_API_KEY_ENV"}}}`)
	}))
	defer server.Close()
	backend, err := NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	backend.ClientValues = map[string]RuntimeValue{
		"server":  {Value: server.URL, Source: "argument"},
		"workdir": {Value: "relative/client/path", Source: "argument"},
	}
	settings, err := backend.RuntimeSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !settings.Supported || !settings.ReadOnly || settings.Scope != "服务端（只读）" || settings.Values["model"].Value != "remote-model" {
		t.Fatalf("server settings=%+v", settings)
	}
	if settings.ClientValues["workdir"].Value != "relative/client/path" || settings.Values["workdir"].Value != "/srv/work" {
		t.Fatalf("client and server directories were conflated: %+v", settings)
	}

	oldServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"Not Found"}}`)
	}))
	defer oldServer.Close()
	oldBackend, err := NewHTTPBackend(oldServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	oldBackend.ClientValues = backend.ClientValues
	settings, err = oldBackend.RuntimeSettings(context.Background())
	if err != nil || settings.Supported || !settings.ReadOnly || len(settings.Values) != 0 {
		t.Fatalf("old server settings=%+v err=%v", settings, err)
	}
	if settings.ClientValues["server"].Value != server.URL {
		t.Fatalf("client settings lost when server config unsupported: %+v", settings.ClientValues)
	}
}

func TestHTTPBackendRuntimeSettingsReportsServerFailuresForRetry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"code":"service_unavailable","message":"configuration store unavailable"}}`)
	}))
	defer server.Close()
	backend, err := NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if settings, err := backend.RuntimeSettings(context.Background()); err == nil || settings.Supported {
		t.Fatalf("temporary server failure was hidden as unsupported: settings=%+v err=%v", settings, err)
	}
}

func TestLocalRuntimeModelChangeIsValidatedAndOnlyBindsNewSessions(t *testing.T) {
	ctx := context.Background()
	service, err := core.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	service.SetDefaultModel(&workflow.ModelConfig{Model: "old-model", BaseURL: "http://127.0.0.1:1234/v1", TimeoutMS: 10000})
	oldSession, err := service.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	settings := RuntimeSettings{Values: map[string]RuntimeValue{
		"model":            {Value: "old-model", Source: "JIG_MODEL"},
		"model-base-url":   {Value: "http://127.0.0.1:1234/v1", Source: "JIG_MODEL_BASE_URL"},
		"model-timeout-ms": {Value: "10000", Source: "JIG_MODEL_TIMEOUT_MS"},
	}}
	backend := NewLocalBackend(service, settings, validateTestRuntimeModel)
	t.Setenv("JIG_MODEL_KEY", "private-token")
	if err := backend.SetRuntimeModel(ctx, &workflow.ModelConfig{
		Model: "new-model", BaseURL: "http://127.0.0.1:1235/v1", APIKeyEnv: "JIG_MODEL_KEY", TimeoutMS: 45000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := backend.SetRuntimeModel(ctx, &workflow.ModelConfig{Model: "invalid", BaseURL: "file:///private-token"}); err == nil {
		t.Fatal("invalid model settings were accepted")
	}
	newSession, err := service.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	oldDefinition, err := service.Workflow(ctx, oldSession.ID)
	if err != nil {
		t.Fatal(err)
	}
	newDefinition, err := service.Workflow(ctx, newSession.ID)
	if err != nil {
		t.Fatal(err)
	}
	if oldDefinition.Model == nil || oldDefinition.Model.Model != "old-model" || newDefinition.Model == nil || newDefinition.Model.Model != "new-model" || newDefinition.Model.TimeoutMS != 45000 {
		t.Fatalf("old=%+v new=%+v", oldDefinition.Model, newDefinition.Model)
	}
	current, err := backend.RuntimeSettings(ctx)
	if err != nil || current.Values["model"].Value != "new-model" || current.Values["model"].Source != "本次 TUI" || current.Values["api-key-env"].Value != "JIG_MODEL_KEY" {
		t.Fatalf("runtime settings=%+v err=%v", current, err)
	}
	encoded, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "private-token") {
		t.Fatalf("credential value leaked in runtime settings: %s", encoded)
	}
	if err := backend.SetRuntimeModel(ctx, nil); err != nil {
		t.Fatal(err)
	}
	current, _ = backend.RuntimeSettings(ctx)
	if current.Values["model"].Value != "" || current.Values["model"].Source != "本次 TUI" {
		t.Fatalf("offline model selection was not reflected: %+v", current.Values["model"])
	}
}

func TestLocalBackendExposesSessionPageHistoryAndRecoveryFailures(t *testing.T) {
	ctx := context.Background()
	service, err := core.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	backend := NewLocalBackend(service, RuntimeSettings{}, nil)
	created, err := backend.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state, err := backend.Append(ctx, created.ID, created.Revision, "保留本地历史")
	if err != nil || state.Revision <= created.Revision {
		t.Fatalf("append state=%+v err=%v", state, err)
	}
	page, err := backend.ListSessions(ctx, 1, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != created.ID {
		t.Fatalf("session page=%+v err=%v", page, err)
	}
	pageState, events, cursor, err := backend.ReadEventPage(ctx, created.ID, 0, 20)
	if err != nil || pageState.ID != created.ID || len(events) == 0 || cursor != events[len(events)-1].Seq {
		t.Fatalf("event page state=%+v events=%+v cursor=%d err=%v", pageState, events, cursor, err)
	}
	failure, err := backend.Failure(ctx, created.ID)
	if err != nil || failure.Session.ID != created.ID || failure.Status != state.Status {
		t.Fatalf("failure view=%+v err=%v", failure, err)
	}
	if _, err := backend.Confirm(ctx, created.ID, state.Revision, "command:test", []byte(`{"exit_code":0}`)); !errors.Is(err, session.ErrInvalid) {
		t.Fatalf("confirm without a pending failure = %v, want invalid", err)
	}
	if _, err := backend.Retry(ctx, created.ID, state.Revision, "command:test"); !errors.Is(err, session.ErrInvalid) {
		t.Fatalf("retry without a recoverable failure = %v, want invalid", err)
	}
}

func TestHTTPBackendMethodsMatchSessionAPIContract(t *testing.T) {
	const sessionID = "session-a"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wantMethod := http.MethodGet
		withBody := false
		switch r.URL.Path {
		case "/api/v1/sessions":
			if r.Method == http.MethodPost {
				wantMethod, withBody = http.MethodPost, true
			} else if r.URL.Query().Get("limit") != "2" || r.URL.Query().Get("cursor") != "cursor-value" {
				t.Errorf("session page query = %q", r.URL.RawQuery)
			}
		case "/api/v1/sessions/" + sessionID:
		case "/api/v1/sessions/" + sessionID + "/messages":
			wantMethod, withBody = http.MethodPost, true
		case "/api/v1/sessions/" + sessionID + "/step":
			wantMethod, withBody = http.MethodPost, true
		case "/api/v1/sessions/" + sessionID + "/confirm":
			wantMethod, withBody = http.MethodPost, true
		case "/api/v1/sessions/" + sessionID + "/retry":
			wantMethod, withBody = http.MethodPost, true
		case "/api/v1/sessions/" + sessionID + "/failure":
		case "/api/v1/sessions/" + sessionID + "/events":
			if r.URL.Query().Get("limit") == "2" {
				if r.URL.Query().Get("after") != "10" {
					t.Errorf("event page cursor = %q, want 10", r.URL.Query().Get("after"))
				}
			} else if r.URL.Query().Get("after") != "9" {
				t.Errorf("event cursor = %q, want 9", r.URL.Query().Get("after"))
			}
		case "/api/v1/sessions/" + sessionID + "/workflow":
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Method != wantMethod {
			t.Errorf("%s method = %s, want %s", r.URL.Path, r.Method, wantMethod)
		}
		if withBody {
			if r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("%s content type = %q", r.URL.Path, r.Header.Get("Content-Type"))
			}
			var body map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode %s request: %v", r.URL.Path, err)
			}
			var want map[string]any
			switch r.URL.Path {
			case "/api/v1/sessions":
				want = map[string]any{"workdir": "/work/project"}
			case "/api/v1/sessions/" + sessionID + "/messages":
				want = map[string]any{"revision": float64(4), "text": "inspect"}
			case "/api/v1/sessions/" + sessionID + "/step":
				want = map[string]any{"revision": float64(5)}
			case "/api/v1/sessions/" + sessionID + "/confirm":
				want = map[string]any{"revision": float64(6), "action": "command:test", "result": map[string]any{"exit_code": float64(0)}}
			case "/api/v1/sessions/" + sessionID + "/retry":
				want = map[string]any{"revision": float64(7), "action": "command:test"}
			}
			encodedWant, _ := json.Marshal(want)
			encodedGot, _ := json.Marshal(body)
			if string(encodedGot) != string(encodedWant) {
				t.Errorf("%s body = %s, want %s", r.URL.Path, encodedGot, encodedWant)
			}
		}

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/sessions":
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, `{"items":[{"session_id":"session-a","revision":8,"status":"paused","work_dir":"/server/work","workflow_version":"workflow-v1","updated_at":null}],"next_cursor":"next"}`)
			} else {
				_, _ = io.WriteString(w, `{"session_id":"session-a","revision":8,"checkpoint_id":"checkpoint-a","workflow_version":"workflow-v1","status":"ready"}`)
			}
		case "/api/v1/sessions/" + sessionID + "/failure":
			_, _ = io.WriteString(w, `{"session":{"session_id":"session-a","revision":8,"status":"failed"},"events":[{"seq":10,"type":"failure_diagnostic"}],"actions":[{"key":"command:test","has_result":false}],"recovery":["retry"]}`)
		case "/api/v1/sessions/" + sessionID + "/events":
			if r.URL.Query().Get("limit") == "2" {
				_, _ = io.WriteString(w, `{"session":{"session_id":"session-a","revision":8,"status":"paused"},"events":[{"seq":11,"session_id":"session-a","type":"step_completed"}],"next_cursor":11}`)
			} else {
				_, _ = io.WriteString(w, `{"session":{"session_id":"session-a","revision":8,"status":"paused"},"events":[{"seq":10,"session_id":"session-a","type":"paused"}],"next_cursor":10}`)
			}
		case "/api/v1/sessions/" + sessionID + "/workflow":
			_, _ = io.WriteString(w, `{"workflow_version":"workflow-v1","definition":{"schema_version":1}}`)
		default:
			_, _ = io.WriteString(w, `{"session_id":"session-a","revision":8,"checkpoint_id":"checkpoint-a","workflow_version":"workflow-v1","status":"ready"}`)
		}
	}))
	defer server.Close()

	backend, err := NewHTTPBackend(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	page, err := backend.ListSessions(ctx, 2, "cursor-value")
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != sessionID || page.Items[0].WorkDir != "/server/work" || page.NextCursor != "next" {
		t.Fatalf("session page=%+v err=%v", page, err)
	}
	checkState := func(got session.Session, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if got.ID != sessionID || got.Revision != 8 || got.Status != "ready" || got.WorkflowVersion != "workflow-v1" {
			t.Errorf("session result = %+v", got)
		}
	}
	state, err := backend.Create(ctx, "/work/project")
	checkState(state, err)
	state, err = backend.Status(ctx, sessionID)
	checkState(state, err)
	state, err = backend.Append(ctx, sessionID, 4, "inspect")
	checkState(state, err)
	state, err = backend.Advance(ctx, sessionID, 5)
	checkState(state, err)
	state, err = backend.Confirm(ctx, sessionID, 6, "command:test", []byte(`{"exit_code":0}`))
	checkState(state, err)
	state, err = backend.Retry(ctx, sessionID, 7, "command:test")
	checkState(state, err)

	failure, err := backend.Failure(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if failure.Session.ID != sessionID || failure.Revision != 8 || failure.Status != "failed" || len(failure.Events) != 1 || failure.Events[0].Seq != 10 || len(failure.Actions) != 1 || failure.Actions[0].Key != "command:test" || len(failure.Recovery) != 1 || failure.Recovery[0] != "retry" {
		t.Fatalf("failure result = %+v", failure)
	}
	state, events, cursor, err := backend.ReadEventBatch(ctx, sessionID, 9)
	if err != nil {
		t.Fatal(err)
	}
	if state.ID != sessionID || state.Status != "paused" || len(events) != 1 || events[0].Seq != 10 || cursor != 10 {
		t.Fatalf("event batch state=%+v events=%+v cursor=%d", state, events, cursor)
	}
	state, events, cursor, err = backend.ReadEventPage(ctx, sessionID, 10, 2)
	if err != nil || state.ID != sessionID || len(events) != 1 || events[0].Seq != 11 || cursor != 11 {
		t.Fatalf("event page state=%+v events=%+v cursor=%d err=%v", state, events, cursor, err)
	}
	definition, err := backend.Workflow(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if definition.Version != "workflow-v1" || definition.SchemaVersion != 1 {
		t.Fatalf("workflow result = %+v", definition)
	}
}

func TestHTTPBackendMapsHTTPAndDecodeErrors(t *testing.T) {
	t.Run("API error envelope", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":{"code":"conflict","message":"revision moved"}}`)
		}))
		defer server.Close()
		backend, err := NewHTTPBackend(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := backend.Status(context.Background(), "session-a"); err == nil || err.Error() != "conflict: revision moved" {
			t.Fatalf("status error = %v, want conflict: revision moved", err)
		}
	})

	t.Run("HTTP status fallback", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{}`)
		}))
		defer server.Close()
		backend, err := NewHTTPBackend(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := backend.Status(context.Background(), "missing"); err == nil || !strings.Contains(err.Error(), "404 Not Found") {
			t.Fatalf("status fallback error = %v", err)
		}
	})

	t.Run("malformed successful body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `not json`)
		}))
		defer server.Close()
		backend, err := NewHTTPBackend(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := backend.Status(context.Background(), "session-a"); err == nil || !strings.Contains(err.Error(), "decode HTTP response") {
			t.Fatalf("decode error = %v", err)
		}
	})

	t.Run("empty target drains body and unsupported request JSON fails", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "ignored response")
		}))
		defer server.Close()
		backend, err := NewHTTPBackend(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if err := backend.request(context.Background(), http.MethodGet, "/empty", nil, nil); err != nil {
			t.Fatalf("request with no decode target: %v", err)
		}
		if err := backend.request(context.Background(), http.MethodPost, "/empty", make(chan int), nil); err == nil {
			t.Fatal("request accepted a JSON body that cannot be marshaled")
		}
	})
}

func TestHTTPBackendSubscribeResumesFromDurableCursorAndForwardsTransientFrames(t *testing.T) {
	var attempts atomic.Int32
	requestCursors := make(chan string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := attempts.Add(1)
		requestCursors <- r.URL.Query().Get("after")
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Errorf("test response writer does not support flush")
			return
		}
		w.WriteHeader(http.StatusOK)
		flusher.Flush()
		switch attempt {
		case 1:
			_, _ = io.WriteString(w, "event: transient\ndata: {\"kind\":\"output_delta\",\"operation_id\":\"op-1\",\"text\":\"draft-one\"}\n\n")
			_, _ = io.WriteString(w, "id: 6\nevent: paused\ndata: {\"seq\":6,\"session_id\":\"session-a\",\"type\":\"paused\"}\n\n")
			flusher.Flush()
		case 2:
			_, _ = io.WriteString(w, "event: transient\ndata: {\"kind\":\"output_delta\",\"operation_id\":\"op-2\",\"text\":\"draft-two\"}\n\n")
			_, _ = io.WriteString(w, "id: 6\nevent: paused\ndata: {\"seq\":6,\"session_id\":\"session-a\",\"type\":\"paused\"}\n\n")
			_, _ = io.WriteString(w, "id: 7\nevent: completed\ndata: {\"seq\":7,\"session_id\":\"session-a\",\"type\":\"completed\"}\n\n")
			flusher.Flush()
		case 3:
			<-r.Context().Done()
		default:
			t.Errorf("unexpected stream retry %d", attempt)
		}
	}))
	defer server.Close()
	backend, err := NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	stream, cancel := backend.Subscribe(context.Background(), "session-a", 4)
	defer cancel()

	items := []StreamItem{
		nextBackendItem(t, stream),
		nextBackendItem(t, stream),
		nextBackendItem(t, stream),
		nextBackendItem(t, stream),
		nextBackendItem(t, stream),
		nextBackendItem(t, stream),
		nextBackendItem(t, stream),
		nextBackendItem(t, stream),
		nextBackendItem(t, stream),
	}
	if !items[0].Ready || items[1].Output == nil || items[1].Output.Text != "draft-one" || items[2].Event == nil || items[2].Event.Seq != 6 || items[3].Error == nil {
		t.Fatalf("first stream items = %+v", items[:4])
	}
	if !items[4].Ready || items[5].Output == nil || items[5].Output.Text != "draft-two" || items[6].Event == nil || items[6].Event.Seq != 7 || items[7].Error == nil || !items[8].Ready {
		t.Fatalf("reconnected stream items = %+v", items[4:])
	}
	for i, want := range []string{"4", "6", "7"} {
		select {
		case got := <-requestCursors:
			if got != want {
				t.Fatalf("stream request %d resumed after %q, want %q", i+1, got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("stream request %d did not arrive", i+1)
		}
	}
	cancel()
	select {
	case _, ok := <-stream:
		if ok {
			t.Fatal("stream remained open after cancellation")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stream did not close after cancellation")
	}
}

func TestReadSSEIgnoresTransientEventIDsWhenAdvancingDurableCursor(t *testing.T) {
	backend := &HTTPBackend{}
	body := strings.NewReader(
		"id: 7\nevent: paused\ndata: {\"seq\":7,\"session_id\":\"s\",\"type\":\"paused\"}\n\n" +
			"id: 99\nevent: transient\ndata: {\"kind\":\"output_delta\",\"operation_id\":\"op\",\"text\":\"live\"}\n\n" +
			"id: 8\nevent: completed\ndata: {\"seq\":8,\"session_id\":\"s\",\"type\":\"completed\"}\n\n",
	)
	items := make(chan StreamItem, 3)
	cursor := backend.readSSE(context.Background(), body, 6, items)
	close(items)
	if cursor != 8 {
		t.Fatalf("durable cursor=%d, want 8; transient ID must not advance it", cursor)
	}
	got := []StreamItem{<-items, <-items, <-items}
	if got[0].Event == nil || got[0].Event.Seq != 7 || got[1].Output == nil || got[1].Output.Text != "live" || got[2].Event == nil || got[2].Event.Seq != 8 {
		t.Fatalf("SSE items = %+v", got)
	}
}

func nextBackendItem(t *testing.T, stream <-chan StreamItem) StreamItem {
	t.Helper()
	select {
	case item, ok := <-stream:
		if !ok {
			t.Fatal("HTTP event stream closed unexpectedly")
		}
		return item
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for HTTP event stream item")
		return StreamItem{}
	}
}

func TestTaskAppendConnectionLossDoesNotResendOrAdvance(t *testing.T) {
	var posts atomic.Int32
	var advances atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/messages"):
			posts.Add(1)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
		case strings.HasSuffix(r.URL.Path, "/step"):
			advances.Add(1)
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = io.WriteString(w, `{"session":{"session_id":"s","revision":1,"status":"ready"},"events":[],"next_cursor":0}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer server.Close()
	backend, err := NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	m := model{ctx: context.Background(), backend: backend, state: session.Session{ID: "s", Revision: 0, Status: "ready"}, demoAllowed: true}
	action := m.submit("task")
	_, refresh := m.Update(action())
	if refresh == nil {
		t.Fatal("missing state refresh")
	}
	_, _ = m.Update(refresh())
	if posts.Load() != 1 || advances.Load() != 0 || m.state.Revision != 1 {
		t.Fatalf("posts=%d advances=%d state=%+v", posts.Load(), advances.Load(), m.state)
	}
}

func TestAdvanceConnectionLossRefreshesWithoutResending(t *testing.T) {
	var steps atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/step") {
			steps.Add(1)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		if strings.HasSuffix(r.URL.Path, "/events") {
			_, _ = io.WriteString(w, `{"session":{"session_id":"s","revision":2,"status":"paused"},"events":[],"next_cursor":0}`)
			return
		}
		t.Errorf("unexpected request %s", r.URL.Path)
	}))
	defer server.Close()
	backend, err := NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	m := model{ctx: context.Background(), backend: backend, state: session.Session{ID: "s", Revision: 1, Status: "ready"}, demoAllowed: true}
	action := m.submit("/run")
	_, refresh := m.Update(action())
	if refresh == nil {
		t.Fatal("missing state refresh")
	}
	_, _ = m.Update(refresh())
	if steps.Load() != 1 || m.state.Revision != 2 || m.state.Status != "paused" {
		t.Fatalf("steps=%d state=%+v", steps.Load(), m.state)
	}
}
