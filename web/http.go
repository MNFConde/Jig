// Package web adapts the core Jig service to the versioned HTTP API.
package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"jig/core"
	"jig/session"
	"jig/workflow"
)

const maxRequestBody = 1 << 20

type API struct {
	service       *core.Service
	workDir       string
	runtimeConfig RuntimeConfig
}

// RuntimeSettingValue contains a safe effective setting and its source. The
// server never stores or returns credential values in this response.
type RuntimeSettingValue struct {
	Value  string `json:"value"`
	Source string `json:"source"`
}

// RuntimeConfig is the server-side subset safe to expose to a remote TUI.
type RuntimeConfig struct {
	Values map[string]RuntimeSettingValue `json:"values"`
}

func New(service *core.Service) http.Handler {
	return NewWithWorkDir(service, ".")
}

// NewWithWorkDir sets the server-side default for new sessions.
func NewWithWorkDir(service *core.Service, workDir string) http.Handler {
	return NewWithRuntimeConfig(service, workDir, RuntimeConfig{Values: map[string]RuntimeSettingValue{
		"workdir": {Value: workDir, Source: "unknown"},
	}})
}

// NewWithRuntimeConfig includes the resolved server-side values available to
// the read-only runtime settings route.
func NewWithRuntimeConfig(service *core.Service, workDir string, runtimeConfig RuntimeConfig) http.Handler {
	a := &API{service: service, workDir: workDir, runtimeConfig: runtimeConfig}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.health)
	mux.HandleFunc("GET /api/v1/workflows/active", a.activeWorkflow)
	mux.HandleFunc("GET /api/v1/runtime/config", a.runtimeConfigView)
	mux.HandleFunc("POST /api/v1/workflows/validate", a.workflow(false))
	mux.HandleFunc("POST /api/v1/workflows/publish", a.workflow(true))
	mux.HandleFunc("POST /api/v1/sessions", a.create)
	mux.HandleFunc("GET /api/v1/sessions", a.sessions)
	mux.HandleFunc("GET /api/v1/sessions/{id}", a.status)
	mux.HandleFunc("GET /api/v1/sessions/{id}/workflow", a.workflowSnapshot)
	mux.HandleFunc("POST /api/v1/sessions/{id}/messages", a.message)
	mux.HandleFunc("POST /api/v1/sessions/{id}/input", a.input)
	mux.HandleFunc("POST /api/v1/sessions/{id}/step", a.step)
	mux.HandleFunc("POST /api/v1/sessions/{id}/confirm", a.confirm)
	mux.HandleFunc("POST /api/v1/sessions/{id}/retry", a.retry)
	mux.HandleFunc("GET /api/v1/sessions/{id}/failure", a.failure)
	mux.HandleFunc("GET /api/v1/sessions/{id}/events", a.events)
	mux.HandleFunc("GET /api/v1/sessions/{id}/events/stream", a.stream)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if err := validateLocalOrigin(r); err != nil {
			writeJSON(w, http.StatusBadRequest, struct {
				Error apiError `json:"error"`
			}{apiError{"invalid_request", err.Error()}})
			return
		}
		if !knownRoute(r.Method, r.URL.Path) {
			status, code := http.StatusNotFound, "not_found"
			if routeExists(r.URL.Path) {
				status, code = http.StatusBadRequest, "invalid_request"
			}
			writeJSON(w, status, struct {
				Error apiError `json:"error"`
			}{apiError{code, http.StatusText(status)}})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func validateLocalOrigin(r *http.Request) error {
	host, err := url.Parse("//" + r.Host)
	if err != nil || host.Hostname() == "" {
		return fmt.Errorf("invalid Host header")
	}
	if !isLoopbackHost(host.Hostname()) {
		return fmt.Errorf("Host must name localhost or a loopback address")
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return fmt.Errorf("invalid Origin header")
		}
		wantScheme := "http"
		if r.TLS != nil {
			wantScheme = "https"
		}
		if !strings.EqualFold(u.Scheme, wantScheme) || !strings.EqualFold(u.Host, r.Host) || !isLoopbackHost(u.Hostname()) {
			return fmt.Errorf("Origin must match the local request origin")
		}
	}
	return nil
}
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func routeExists(path string) bool {
	if path == "/healthz" || path == "/api/v1/workflows/active" || path == "/api/v1/runtime/config" || path == "/api/v1/workflows/validate" || path == "/api/v1/workflows/publish" || path == "/api/v1/sessions" {
		return true
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	return len(parts) == 4 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "sessions" && parts[3] != "" ||
		len(parts) == 5 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "sessions" && parts[3] != "" && (parts[4] == "workflow" || parts[4] == "messages" || parts[4] == "input" || parts[4] == "step" || parts[4] == "confirm" || parts[4] == "retry" || parts[4] == "failure" || parts[4] == "events") ||
		len(parts) == 6 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "sessions" && parts[3] != "" && parts[4] == "events" && parts[5] == "stream"
}
func knownRoute(method, path string) bool {
	if method == http.MethodGet && (path == "/healthz" || path == "/api/v1/workflows/active" || path == "/api/v1/runtime/config" || path == "/api/v1/sessions" || validSessionBase(path) || validSessionSubpath(path, "workflow") || validSessionSubpath(path, "failure") || validSessionSubpath(path, "events") || validSessionSubpath(path, "events/stream")) {
		return true
	}
	if method == http.MethodPost && (path == "/api/v1/workflows/validate" || path == "/api/v1/workflows/publish" || path == "/api/v1/sessions" || validSessionSubpath(path, "messages") || validSessionSubpath(path, "input") || validSessionSubpath(path, "step") || validSessionSubpath(path, "confirm") || validSessionSubpath(path, "retry")) {
		return true
	}
	return false
}
func validSessionBase(path string) bool {
	p := strings.Split(strings.Trim(path, "/"), "/")
	return len(p) == 4 && p[0] == "api" && p[1] == "v1" && p[2] == "sessions" && p[3] != ""
}
func validSessionSubpath(path, suffix string) bool {
	p := strings.Split(strings.Trim(path, "/"), "/")
	tail := strings.Split(suffix, "/")
	if len(p) != 4+len(tail) || p[0] != "api" || p[1] != "v1" || p[2] != "sessions" || p[3] == "" {
		return false
	}
	for i, v := range tail {
		if p[4+i] != v {
			return false
		}
	}
	return true
}

type sessionResult struct {
	SessionID       string                 `json:"session_id"`
	Revision        int64                  `json:"revision"`
	CheckpointID    string                 `json:"checkpoint_id"`
	WorkflowVersion string                 `json:"workflow_version"`
	Status          string                 `json:"status"`
	Diagnostic      string                 `json:"diagnostic,omitempty"`
	Clarification   *session.Clarification `json:"clarification,omitempty"`
}

func result(s session.Session) sessionResult {
	return sessionResult{s.ID, s.Revision, s.CheckpointID, s.WorkflowVersion, s.Status, s.Diagnostic, s.Clarification}
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func (a *API) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, struct {
		Status string `json:"status"`
	}{"ok"})
}

func (a *API) activeWorkflow(w http.ResponseWriter, r *http.Request) {
	definition, err := a.service.ActiveWorkflow(r.Context())
	if err != nil {
		a.fail(w, session.Session{}, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		WorkflowVersion string              `json:"workflow_version"`
		Definition      workflow.Definition `json:"definition"`
	}{definition.Version, definition})
}

func (a *API) runtimeConfigView(w http.ResponseWriter, _ *http.Request) {
	values := safeRuntimeConfig(a.runtimeConfig.Values)
	writeJSON(w, http.StatusOK, RuntimeConfig{Values: values})
}

func safeRuntimeConfig(input map[string]RuntimeSettingValue) map[string]RuntimeSettingValue {
	keys := []string{"workdir", "model", "model-base-url", "model-timeout-ms", "api-key-env", "listen"}
	values := make(map[string]RuntimeSettingValue, len(keys))
	for _, key := range keys {
		value, ok := input[key]
		if !ok {
			value.Source = "unknown"
		}
		if !safeRuntimeSource(value.Source) || !safeRuntimeValue(key, value.Value) {
			value.Value = ""
			value.Source = "unknown"
		}
		values[key] = value
	}
	return values
}

func safeRuntimeSource(source string) bool {
	if source == "argument" || source == "default" || source == "library" || source == "unknown" {
		return true
	}
	if strings.HasPrefix(source, "JIG_") {
		for _, r := range source[len("JIG_"):] {
			if (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
				return false
			}
		}
		return true
	}
	return false
}

func safeRuntimeValue(key, value string) bool {
	switch key {
	case "model-base-url":
		if value == "" {
			return true
		}
		u, err := url.Parse(value)
		return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil && !u.ForceQuery && u.RawQuery == "" && u.Fragment == ""
	case "api-key-env":
		if value == "" {
			return true
		}
		for i, r := range value {
			if i == 0 && (r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') {
				continue
			}
			if i > 0 && (r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
				continue
			}
			return false
		}
		return true
	case "model-timeout-ms":
		if value == "" {
			return true
		}
		timeout, err := strconv.Atoi(value)
		return err == nil && timeout > 0 && timeout <= workflow.MaximumTimeoutMS
	case "listen":
		if value == "" {
			return true
		}
		host, port, err := net.SplitHostPort(value)
		if err != nil || host == "" {
			return false
		}
		n, err := strconv.Atoi(port)
		return err == nil && n >= 0 && n <= 65535
	default:
		return true
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, out any) error {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" || (params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8")) {
		return fmt.Errorf("%w: Content-Type must be application/json with UTF-8", session.ErrInvalid)
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	payload, err := io.ReadAll(r.Body)
	if err != nil {
		return fmt.Errorf("%w: read request body: %v", session.ErrInvalid, err)
	}
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("%w: request body must be a JSON object", session.ErrInvalid)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%w: invalid JSON request: %v", session.ErrInvalid, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("%w: request must contain one JSON value", session.ErrInvalid)
	}
	return nil
}
func (a *API) workflow(publish bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var raw json.RawMessage
		if err := decodeBody(w, r, &raw); err != nil {
			a.fail(w, session.Session{}, err)
			return
		}
		var p core.Publication
		var err error
		if publish {
			p, err = a.service.PublishWorkflow(r.Context(), raw)
		} else {
			p, err = core.ValidateWorkflow(r.Context(), raw)
		}
		if err != nil {
			a.fail(w, session.Session{}, err)
			return
		}
		writeJSON(w, http.StatusOK, p)
	}
}
func (a *API) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WorkDir string `json:"workdir"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		a.fail(w, session.Session{}, err)
		return
	}
	if req.WorkDir == "" {
		req.WorkDir = a.workDir
	}
	s, err := a.service.Create(r.Context(), req.WorkDir)
	if err != nil {
		a.fail(w, s, err)
		return
	}
	writeJSON(w, http.StatusCreated, result(s))
}
func (a *API) status(w http.ResponseWriter, r *http.Request) {
	s, e := a.service.Status(r.Context(), r.PathValue("id"))
	if e != nil {
		a.fail(w, s, e)
		return
	}
	writeJSON(w, 200, result(s))
}

func (a *API) workflowSnapshot(w http.ResponseWriter, r *http.Request) {
	definition, err := a.service.Workflow(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, session.Session{}, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		WorkflowVersion string              `json:"workflow_version"`
		Definition      workflow.Definition `json:"definition"`
	}{definition.Version, definition})
}
func (a *API) message(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision *int64 `json:"revision"`
		Text     string `json:"text"`
	}
	if e := decodeBody(w, r, &req); e != nil {
		a.fail(w, session.Session{}, e)
		return
	}
	if req.Revision == nil {
		a.fail(w, session.Session{}, fmt.Errorf("%w: revision is required", session.ErrInvalid))
		return
	}
	s, e := a.service.Append(r.Context(), r.PathValue("id"), *req.Revision, req.Text)
	if e != nil {
		a.fail(w, s, e)
		return
	}
	writeJSON(w, 200, result(s))
}
func (a *API) step(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision *int64 `json:"revision"`
	}
	if e := decodeBody(w, r, &req); e != nil {
		a.fail(w, session.Session{}, e)
		return
	}
	if req.Revision == nil {
		a.fail(w, session.Session{}, fmt.Errorf("%w: revision is required", session.ErrInvalid))
		return
	}
	s, e := a.service.Advance(r.Context(), r.PathValue("id"), *req.Revision)
	if e != nil {
		a.fail(w, s, e)
		return
	}
	writeJSON(w, 200, result(s))
}
func (a *API) input(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision *int64 `json:"revision"`
		Text     string `json:"text"`
		Intent   string `json:"intent"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		a.fail(w, session.Session{}, err)
		return
	}
	if req.Revision == nil {
		a.fail(w, session.Session{}, fmt.Errorf("%w: revision is required", session.ErrInvalid))
		return
	}
	turn, err := a.service.Input(r.Context(), r.PathValue("id"), *req.Revision, req.Text, req.Intent)
	if err != nil {
		a.fail(w, turn.Session, err)
		return
	}
	writeJSON(w, http.StatusOK, turn)
}
func (a *API) confirm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision *int64          `json:"revision"`
		Action   string          `json:"action"`
		Result   json.RawMessage `json:"result"`
	}
	if e := decodeBody(w, r, &req); e != nil {
		a.fail(w, session.Session{}, e)
		return
	}
	if req.Revision == nil {
		a.fail(w, session.Session{}, fmt.Errorf("%w: revision is required", session.ErrInvalid))
		return
	}
	s, e := a.service.Confirm(r.Context(), r.PathValue("id"), *req.Revision, req.Action, req.Result)
	if e != nil {
		a.fail(w, s, e)
		return
	}
	writeJSON(w, 200, result(s))
}
func (a *API) retry(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision *int64 `json:"revision"`
		Action   string `json:"action,omitempty"`
	}
	if e := decodeBody(w, r, &req); e != nil {
		a.fail(w, session.Session{}, e)
		return
	}
	if req.Revision == nil {
		a.fail(w, session.Session{}, fmt.Errorf("%w: revision is required", session.ErrInvalid))
		return
	}
	s, e := a.service.Retry(r.Context(), r.PathValue("id"), *req.Revision, req.Action)
	if e != nil {
		a.fail(w, s, e)
		return
	}
	writeJSON(w, 200, result(s))
}
func (a *API) failure(w http.ResponseWriter, r *http.Request) {
	f, e := a.service.Failure(r.Context(), r.PathValue("id"))
	if e != nil {
		a.fail(w, f.Session, e)
		return
	}
	writeJSON(w, 200, struct {
		Session  sessionResult    `json:"session"`
		Events   []session.Event  `json:"events"`
		Actions  []session.Action `json:"actions"`
		Recovery []string         `json:"recovery"`
	}{result(f.Session), f.Events, f.Actions, f.Recovery})
}
func parseAfter(r *http.Request) (int64, error) {
	v := r.URL.Query().Get("after")
	if v == "" {
		return 0, nil
	}
	n, e := strconv.ParseInt(v, 10, 64)
	if e != nil || n < 0 {
		return 0, fmt.Errorf("%w: after must be a nonnegative integer", session.ErrInvalid)
	}
	return n, nil
}

func parseOptionalLimit(r *http.Request, max int) (int, bool, error) {
	values, ok := r.URL.Query()["limit"]
	if !ok {
		return 0, false, nil
	}
	if len(values) != 1 || values[0] == "" {
		return 0, true, fmt.Errorf("%w: limit must occur once and be a positive integer", session.ErrInvalid)
	}
	limit, err := strconv.Atoi(values[0])
	if err != nil || limit < 1 || limit > max {
		return 0, true, fmt.Errorf("%w: limit must be between 1 and %d", session.ErrInvalid, max)
	}
	return limit, true, nil
}

func (a *API) sessions(w http.ResponseWriter, r *http.Request) {
	limit, hasLimit, err := parseOptionalLimit(r, 100)
	if err != nil {
		a.fail(w, session.Session{}, err)
		return
	}
	if !hasLimit {
		limit = 20
	}
	cursors := r.URL.Query()["cursor"]
	if len(cursors) > 1 {
		a.fail(w, session.Session{}, fmt.Errorf("%w: cursor must occur at most once", session.ErrInvalid))
		return
	}
	cursor := ""
	if len(cursors) == 1 {
		cursor = cursors[0]
	}
	page, err := a.service.ListSessions(r.Context(), limit, cursor)
	if err != nil {
		a.fail(w, session.Session{}, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a *API) events(w http.ResponseWriter, r *http.Request) {
	after, e := parseAfter(r)
	if e != nil {
		a.fail(w, session.Session{}, e)
		return
	}
	limit, hasLimit, e := parseOptionalLimit(r, 1000)
	if e != nil {
		a.fail(w, session.Session{}, e)
		return
	}
	var s session.Session
	var events []session.Event
	var next int64
	if hasLimit {
		s, events, next, e = a.service.ReadEventPage(r.Context(), r.PathValue("id"), after, limit)
	} else {
		s, events, next, e = a.service.ReadEventBatch(r.Context(), r.PathValue("id"), after)
	}
	if e != nil {
		a.fail(w, s, e)
		return
	}
	writeJSON(w, 200, struct {
		Session    sessionResult   `json:"session"`
		Events     []session.Event `json:"events"`
		NextCursor int64           `json:"next_cursor"`
	}{result(s), events, next})
}

func (a *API) stream(w http.ResponseWriter, r *http.Request) {
	output, stopOutput := a.service.SubscribeOutput(r.Context(), r.PathValue("id"))
	defer stopOutput()
	var after int64
	var err error
	if id := r.Header.Get("Last-Event-ID"); id != "" {
		after, err = strconv.ParseInt(id, 10, 64)
		if err != nil || after < 0 {
			a.fail(w, session.Session{}, fmt.Errorf("%w: Last-Event-ID must be a nonnegative integer", session.ErrInvalid))
			return
		}
	} else {
		after, err = parseAfter(r)
		if err != nil {
			a.fail(w, session.Session{}, err)
			return
		}
	}
	state, initial, next, err := a.service.ReadEventBatch(r.Context(), r.PathValue("id"), after)
	if err != nil {
		a.fail(w, state, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		a.fail(w, session.Session{}, errors.New("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	ticker := time.NewTicker(time.Second)
	heartbeat := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	defer heartbeat.Stop()
	for {
		events := initial
		initial = nil
		if events == nil {
			state, events, next, err = a.service.ReadEventBatch(r.Context(), r.PathValue("id"), after)
			if err != nil {
				return
			}
		}
		_ = state
		for _, event := range events {
			payload, e := json.Marshal(event)
			if e != nil {
				return
			}
			if _, e = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", event.Seq, event.Type, payload); e != nil {
				return
			}
			after = event.Seq
			flusher.Flush()
		}
		if next > after {
			after = next
		}
		select {
		case <-r.Context().Done():
			return
		case frame, ok := <-output:
			if !ok {
				return
			}
			payload, marshalErr := json.Marshal(frame)
			if marshalErr != nil {
				return
			}
			if _, writeErr := fmt.Fprintf(w, "event: transient\ndata: %s\n\n", payload); writeErr != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
		case <-heartbeat.C:
			if _, e := io.WriteString(w, ": heartbeat\n\n"); e != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (a *API) fail(w http.ResponseWriter, s session.Session, err error) {
	status, code := http.StatusInternalServerError, "internal_error"
	switch {
	case errors.Is(err, session.ErrInvalid):
		status, code = http.StatusBadRequest, "invalid_request"
	case errors.Is(err, session.ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, session.ErrConflict):
		status, code = http.StatusConflict, "conflict"
	case errors.Is(err, session.ErrPending):
		status, code = http.StatusConflict, "pending_confirmation"
	case errors.Is(err, session.ErrClarificationRequired):
		status, code = http.StatusConflict, "clarification_required"
	case errors.Is(err, core.ErrInvalidPlan):
		status, code = http.StatusUnprocessableEntity, "invalid_plan"
	case errors.Is(err, core.ErrExecutionFailed):
		status, code = http.StatusUnprocessableEntity, "execution_error"
	}
	message := strings.TrimSpace(err.Error())
	if code == "internal_error" {
		message = "internal server error"
	}
	body := struct {
		Error   apiError       `json:"error"`
		Session *sessionResult `json:"session,omitempty"`
	}{Error: apiError{code, message}}
	if s.ID != "" {
		v := result(s)
		body.Session = &v
	}
	writeJSON(w, status, body)
}
