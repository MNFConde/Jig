// Package tui provides the interactive terminal interface and its backends.
package tui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"jig/core"
	"jig/session"
	"jig/workflow"
)

// StreamItem is either a transient model output frame or a committed event.
type StreamItem struct {
	Output *core.OutputFrame
	Event  *session.Event
	State  *session.Session
	Error  error
	Ready  bool
}

// Backend is the small set of session operations the terminal interface needs.
type Backend interface {
	Create(context.Context, string) (session.Session, error)
	Status(context.Context, string) (session.Session, error)
	Append(context.Context, string, int64, string) (session.Session, error)
	Advance(context.Context, string, int64) (session.Session, error)
	Confirm(context.Context, string, int64, string, []byte) (session.Session, error)
	Retry(context.Context, string, int64, string) (session.Session, error)
	Failure(context.Context, string) (session.Failure, error)
	ReadEventBatch(context.Context, string, int64) (session.Session, []session.Event, int64, error)
	Workflow(context.Context, string) (workflow.Definition, error)
	Subscribe(context.Context, string, int64) (<-chan StreamItem, func())
}

// SessionLister is implemented by backends that can browse durable sessions.
type SessionLister interface {
	ListSessions(context.Context, int, string) (session.SessionPage, error)
}

// EventPager exposes bounded reads while keeping the legacy unbounded method.
type EventPager interface {
	ReadEventPage(context.Context, string, int64, int) (session.Session, []session.Event, int64, error)
}

// WorkflowBackend exposes workflow management without coupling the session
// interface to capabilities that older or test backends may not implement.
type InputBackend interface {
	Input(context.Context, string, int64, string, string) (session.InputResult, error)
}

type DemoBackend interface {
	CreateDemo(context.Context, string) (session.Session, error)
}

type WorkflowBackend interface {
	ActiveWorkflow(context.Context) (workflow.Definition, error)
	ValidateWorkflow(context.Context, []byte) (core.Publication, error)
	PublishWorkflow(context.Context, []byte) (core.Publication, error)
}

// RuntimeValue is a safe effective setting and its source. It never contains a
// credential value; api-key-env is only the referenced environment variable name.
type RuntimeValue struct {
	Value  string `json:"value"`
	Source string `json:"source"`
}

// RuntimeSettings separates the process that executes the model from the
// client process that connects to it.
type RuntimeSettings struct {
	Scope        string                  `json:"scope,omitempty"`
	Values       map[string]RuntimeValue `json:"values"`
	ClientValues map[string]RuntimeValue `json:"client_values,omitempty"`
	Supported    bool                    `json:"supported"`
	ReadOnly     bool                    `json:"read_only"`
}

// RuntimeSettingsBackend exposes the settings view without adding settings to
// the core session operation interface.
type RuntimeSettingsBackend interface {
	RuntimeSettings(context.Context) (RuntimeSettings, error)
}

// RuntimeModelBackend can change only process-local defaults for future
// default-workflow sessions.
type RuntimeModelBackend interface {
	SetRuntimeModel(context.Context, *workflow.ModelConfig) error
}

// RuntimeModelValidator is supplied by the application entry point so the TUI
// can reuse config resolution without depending on the config package.
type RuntimeModelValidator func(*workflow.ModelConfig) (*workflow.ModelConfig, error)

type runtimeSettingsState struct {
	mu       sync.RWMutex
	settings RuntimeSettings
}

func newRuntimeSettingsState(settings RuntimeSettings) *runtimeSettingsState {
	settings.Scope = "本地进程"
	settings.Supported = true
	settings.ReadOnly = false
	return &runtimeSettingsState{settings: cloneRuntimeSettings(settings)}
}

func (s *runtimeSettingsState) snapshot() RuntimeSettings {
	if s == nil {
		return RuntimeSettings{Scope: "本地进程", Values: map[string]RuntimeValue{}, Supported: true}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneRuntimeSettings(s.settings)
}

func (s *runtimeSettingsState) updateModel(model *workflow.ModelConfig) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settings.Values == nil {
		s.settings.Values = make(map[string]RuntimeValue)
	}
	values := s.settings.Values
	values["model"] = RuntimeValue{Source: "本次 TUI"}
	values["model-base-url"] = RuntimeValue{Source: "本次 TUI"}
	values["api-key-env"] = RuntimeValue{Source: "本次 TUI"}
	if model == nil {
		return
	}
	values["model"] = RuntimeValue{Value: model.Model, Source: "本次 TUI"}
	values["model-base-url"] = RuntimeValue{Value: model.BaseURL, Source: "本次 TUI"}
	values["api-key-env"] = RuntimeValue{Value: model.APIKeyEnv, Source: "本次 TUI"}
	values["model-timeout-ms"] = RuntimeValue{Value: strconv.Itoa(model.TimeoutMS), Source: "本次 TUI"}
}

func cloneRuntimeSettings(settings RuntimeSettings) RuntimeSettings {
	clone := settings
	clone.Values = cloneRuntimeValues(settings.Values)
	clone.ClientValues = cloneRuntimeValues(settings.ClientValues)
	return clone
}

func cloneRuntimeValues(values map[string]RuntimeValue) map[string]RuntimeValue {
	if values == nil {
		return nil
	}
	clone := make(map[string]RuntimeValue, len(values))
	for key, value := range values {
		clone[key] = value
	}
	return clone
}

type LocalBackend struct {
	Service       *core.Service
	settings      *runtimeSettingsState
	validateModel RuntimeModelValidator
}

// NewLocalBackend adds the process configuration used by the settings page.
func NewLocalBackend(service *core.Service, settings RuntimeSettings, validateModel RuntimeModelValidator) LocalBackend {
	return LocalBackend{Service: service, settings: newRuntimeSettingsState(settings), validateModel: validateModel}
}

func (b LocalBackend) RuntimeSettings(context.Context) (RuntimeSettings, error) {
	return b.settings.snapshot(), nil
}

func (b LocalBackend) SetRuntimeModel(ctx context.Context, model *workflow.ModelConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.Service == nil {
		return errors.New("local Jig service is unavailable")
	}
	var validated *workflow.ModelConfig
	if model != nil {
		if b.validateModel == nil {
			return errors.New("local runtime model validator is unavailable")
		}
		var err error
		validated, err = b.validateModel(model)
		if err != nil {
			return err
		}
	}
	b.Service.SetDefaultModel(validated)
	b.settings.updateModel(validated)
	return nil
}

func (b LocalBackend) ListSessions(ctx context.Context, limit int, cursor string) (session.SessionPage, error) {
	return b.Service.ListSessions(ctx, limit, cursor)
}
func (b LocalBackend) RecentSessions(ctx context.Context) ([]session.Session, error) {
	return b.Service.RecentSessions(ctx)
}
func (b LocalBackend) Create(ctx context.Context, workDir string) (session.Session, error) {
	return b.Service.Create(ctx, workDir)
}

func (b LocalBackend) CreateDemo(ctx context.Context, workDir string) (session.Session, error) {
	return b.Service.CreateDemo(ctx, workDir)
}
func (b LocalBackend) Status(ctx context.Context, id string) (session.Session, error) {
	return b.Service.Status(ctx, id)
}
func (b LocalBackend) Append(ctx context.Context, id string, revision int64, text string) (session.Session, error) {
	return b.Service.Append(ctx, id, revision, text)
}
func (b LocalBackend) Input(ctx context.Context, id string, revision int64, text, intent string) (session.InputResult, error) {
	return b.Service.Input(ctx, id, revision, text, intent)
}
func (b LocalBackend) Advance(ctx context.Context, id string, revision int64) (session.Session, error) {
	return b.Service.Advance(ctx, id, revision)
}
func (b LocalBackend) Confirm(ctx context.Context, id string, revision int64, action string, result []byte) (session.Session, error) {
	return b.Service.Confirm(ctx, id, revision, action, result)
}
func (b LocalBackend) Retry(ctx context.Context, id string, revision int64, action string) (session.Session, error) {
	return b.Service.Retry(ctx, id, revision, action)
}
func (b LocalBackend) Failure(ctx context.Context, id string) (session.Failure, error) {
	return b.Service.Failure(ctx, id)
}
func (b LocalBackend) ReadEventBatch(ctx context.Context, id string, after int64) (session.Session, []session.Event, int64, error) {
	return b.Service.ReadEventBatch(ctx, id, after)
}
func (b LocalBackend) ReadEventPage(ctx context.Context, id string, after int64, limit int) (session.Session, []session.Event, int64, error) {
	return b.Service.ReadEventPage(ctx, id, after, limit)
}
func (b LocalBackend) Workflow(ctx context.Context, id string) (workflow.Definition, error) {
	return b.Service.Workflow(ctx, id)
}
func (b LocalBackend) ActiveWorkflow(ctx context.Context) (workflow.Definition, error) {
	return b.Service.ActiveWorkflow(ctx)
}
func (b LocalBackend) ValidateWorkflow(ctx context.Context, input []byte) (core.Publication, error) {
	return core.ValidateWorkflow(ctx, input)
}
func (b LocalBackend) PublishWorkflow(ctx context.Context, input []byte) (core.Publication, error) {
	return b.Service.PublishWorkflow(ctx, input)
}
func (b LocalBackend) Subscribe(ctx context.Context, id string, after int64) (<-chan StreamItem, func()) {
	ctx, cancel := context.WithCancel(ctx)
	out := make(chan StreamItem, 64)
	frames, stopFrames := b.Service.SubscribeOutput(ctx, id)
	go func() {
		defer close(out)
		ticker := time.NewTicker(300 * time.Millisecond)
		defer ticker.Stop()
		defer func() {
			if stopFrames != nil {
				stopFrames()
			}
		}()
		cursor := after
		for {
			select {
			case <-ctx.Done():
				return
			case frame, ok := <-frames:
				if !ok {
					if ctx.Err() != nil {
						return
					}
					select {
					case out <- StreamItem{Error: errors.New("output observer disconnected; reconnecting from durable events")}:
					case <-ctx.Done():
						return
					}
					frames, stopFrames = b.Service.SubscribeOutput(ctx, id)
					continue
				}
				select {
				case out <- StreamItem{Output: &frame}:
				case <-ctx.Done():
					return
				}
			case <-ticker.C:
				_, events, next, err := b.Service.ReadEventBatch(ctx, id, cursor)
				if err != nil {
					select {
					case out <- StreamItem{Error: err}:
					case <-ctx.Done():
					}
					return
				}
				for i := range events {
					event := events[i]
					cursor = event.Seq
					select {
					case out <- StreamItem{Event: &event}:
					case <-ctx.Done():
						return
					}
				}
				if next > cursor {
					cursor = next
				}
			}
		}
	}()
	return out, cancel
}

type HTTPBackend struct {
	BaseURL      string
	Client       *http.Client
	ClientValues map[string]RuntimeValue
}

func (*HTTPBackend) Remote() bool { return true }

func NewHTTPBackend(base string) (*HTTPBackend, error) {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("server URL must be an absolute http(s) URL without credentials, query, or fragment")
	}
	return &HTTPBackend{BaseURL: strings.TrimRight(base, "/"), Client: &http.Client{Timeout: 0}}, nil
}

type httpAPIError struct {
	Status   int
	snapshot session.Session
	Code     string
	Message  string
}

func (e *httpAPIError) Error() string {
	if e.Code == "" {
		return e.Message
	}
	return e.Code + ": " + e.Message
}

type apiState struct {
	SessionID       string                 `json:"session_id"`
	Revision        int64                  `json:"revision"`
	CheckpointID    string                 `json:"checkpoint_id"`
	WorkflowVersion string                 `json:"workflow_version"`
	Status          string                 `json:"status"`
	Diagnostic      string                 `json:"diagnostic,omitempty"`
	Clarification   *session.Clarification `json:"clarification,omitempty"`
}

func (r apiState) session() session.Session {
	return session.Session{ID: r.SessionID, Revision: r.Revision, CheckpointID: r.CheckpointID, WorkflowVersion: r.WorkflowVersion, Status: r.Status, Diagnostic: r.Diagnostic, Clarification: r.Clarification}
}

func (b *HTTPBackend) request(ctx context.Context, method, path string, body any, target any) error {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = strings.NewReader(string(payload))
	}
	req, err := http.NewRequestWithContext(ctx, method, b.BaseURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var failure struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
			Session *apiState `json:"session"`
		}
		decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&failure)
		message := failure.Error.Message
		if message == "" {
			message = resp.Status
		}
		apiErr := &httpAPIError{Status: resp.StatusCode, Code: failure.Error.Code, Message: message}
		if decodeErr == nil && failure.Session != nil && (resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusUnprocessableEntity) {
			apiErr.snapshot = failure.Session.session()
		}
		return apiErr
	}
	if target == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
		return fmt.Errorf("decode HTTP response: %w", err)
	}
	return nil
}

func (b *HTTPBackend) RuntimeSettings(ctx context.Context) (RuntimeSettings, error) {
	var result struct {
		Values map[string]RuntimeValue `json:"values"`
	}
	if err := b.request(ctx, http.MethodGet, "/api/v1/runtime/config", nil, &result); err != nil {
		if apiErr, ok := errors.AsType[*httpAPIError](err); ok && apiErr.Code == "not_found" {
			return RuntimeSettings{
				Scope: "服务端（只读）", Values: map[string]RuntimeValue{}, ClientValues: cloneRuntimeValues(b.ClientValues),
				Supported: false, ReadOnly: true,
			}, nil
		}
		return RuntimeSettings{}, fmt.Errorf("读取服务端运行配置失败：%w", err)
	}
	return RuntimeSettings{
		Scope: "服务端（只读）", Values: result.Values, ClientValues: cloneRuntimeValues(b.ClientValues),
		Supported: true, ReadOnly: true,
	}, nil
}

func (b *HTTPBackend) Create(ctx context.Context, workDir string) (session.Session, error) {
	var result apiState
	err := b.request(ctx, http.MethodPost, "/api/v1/sessions", map[string]string{"workdir": workDir}, &result)
	return result.session(), err
}
func (b *HTTPBackend) ListSessions(ctx context.Context, limit int, cursor string) (session.SessionPage, error) {
	query := url.Values{}
	query.Set("limit", strconv.Itoa(limit))
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var result session.SessionPage
	err := b.request(ctx, http.MethodGet, "/api/v1/sessions?"+query.Encode(), nil, &result)
	return result, err
}
func (b *HTTPBackend) Status(ctx context.Context, id string) (session.Session, error) {
	var result apiState
	err := b.request(ctx, http.MethodGet, sessionPath(id), nil, &result)
	return result.session(), err
}

// A failed write may still have committed. Ignore partial success bodies and
// accept only a matching, non-stale snapshot from the error envelope.
func writeResult(id string, revision int64, state session.Session, err error) (session.Session, error) {
	if err == nil {
		return state, nil
	}
	if api, ok := errors.AsType[*httpAPIError](err); ok && api.snapshot.ID == id && api.snapshot.Revision >= revision && api.snapshot.Status != "" {
		return api.snapshot, err
	}
	return session.Session{}, err
}

func (b *HTTPBackend) Append(ctx context.Context, id string, revision int64, text string) (session.Session, error) {
	var result apiState
	err := b.request(ctx, http.MethodPost, sessionPath(id)+"/messages", map[string]any{"revision": revision, "text": text}, &result)
	return writeResult(id, revision, result.session(), err)
}
func (b *HTTPBackend) Input(ctx context.Context, id string, revision int64, text, intent string) (session.InputResult, error) {
	var result session.InputResult
	err := b.request(ctx, http.MethodPost, sessionPath(id)+"/input", map[string]any{"revision": revision, "text": text, "intent": intent}, &result)
	var apiErr *httpAPIError
	if errors.As(err, &apiErr) && apiErr.Code == "not_found" && apiErr.Message == http.StatusText(http.StatusNotFound) {
		err = errors.New("服务端不支持对话输入，请升级。旧服务可用 /add TEXT 追加消息，再用 /run 显式推进")
	}
	if err != nil {
		state, err := writeResult(id, revision, session.Session{}, err)
		return session.InputResult{Session: state}, err
	}
	return result, nil
}
func (b *HTTPBackend) Advance(ctx context.Context, id string, revision int64) (session.Session, error) {
	var result apiState
	err := b.request(ctx, http.MethodPost, sessionPath(id)+"/step", map[string]int64{"revision": revision}, &result)
	return writeResult(id, revision, result.session(), err)
}
func (b *HTTPBackend) Confirm(ctx context.Context, id string, revision int64, action string, resultJSON []byte) (session.Session, error) {
	var result apiState
	body := struct {
		Revision int64           `json:"revision"`
		Action   string          `json:"action"`
		Result   json.RawMessage `json:"result"`
	}{revision, action, json.RawMessage(resultJSON)}
	err := b.request(ctx, http.MethodPost, sessionPath(id)+"/confirm", body, &result)
	return writeResult(id, revision, result.session(), err)
}
func (b *HTTPBackend) Retry(ctx context.Context, id string, revision int64, action string) (session.Session, error) {
	var result apiState
	err := b.request(ctx, http.MethodPost, sessionPath(id)+"/retry", map[string]any{"revision": revision, "action": action}, &result)
	return writeResult(id, revision, result.session(), err)
}
func (b *HTTPBackend) Failure(ctx context.Context, id string) (session.Failure, error) {
	var result struct {
		Session  apiState         `json:"session"`
		Events   []session.Event  `json:"events"`
		Actions  []session.Action `json:"actions"`
		Recovery []string         `json:"recovery"`
	}
	err := b.request(ctx, http.MethodGet, sessionPath(id)+"/failure", nil, &result)
	return session.Failure{Session: result.Session.session(), Revision: result.Session.Revision, Status: result.Session.Status, Events: result.Events, Actions: result.Actions, Recovery: result.Recovery}, err
}
func (b *HTTPBackend) ReadEventBatch(ctx context.Context, id string, after int64) (session.Session, []session.Event, int64, error) {
	var result struct {
		Session    apiState        `json:"session"`
		Events     []session.Event `json:"events"`
		NextCursor int64           `json:"next_cursor"`
	}
	err := b.request(ctx, http.MethodGet, sessionPath(id)+"/events?after="+strconv.FormatInt(after, 10), nil, &result)
	return result.Session.session(), result.Events, result.NextCursor, err
}
func (b *HTTPBackend) ReadEventPage(ctx context.Context, id string, after int64, limit int) (session.Session, []session.Event, int64, error) {
	var result struct {
		Session    apiState        `json:"session"`
		Events     []session.Event `json:"events"`
		NextCursor int64           `json:"next_cursor"`
	}
	path := fmt.Sprintf("%s/events?after=%d&limit=%d", sessionPath(id), after, limit)
	err := b.request(ctx, http.MethodGet, path, nil, &result)
	return result.Session.session(), result.Events, result.NextCursor, err
}
func (b *HTTPBackend) Workflow(ctx context.Context, id string) (workflow.Definition, error) {
	var result struct {
		WorkflowVersion string              `json:"workflow_version"`
		Definition      workflow.Definition `json:"definition"`
	}
	err := b.request(ctx, http.MethodGet, sessionPath(id)+"/workflow", nil, &result)
	result.Definition.Version = result.WorkflowVersion
	return result.Definition, err
}

func (b *HTTPBackend) ActiveWorkflow(ctx context.Context) (workflow.Definition, error) {
	var result struct {
		WorkflowVersion string              `json:"workflow_version"`
		Definition      workflow.Definition `json:"definition"`
	}
	err := b.request(ctx, http.MethodGet, "/api/v1/workflows/active", nil, &result)
	result.Definition.Version = result.WorkflowVersion
	return result.Definition, err
}

func (b *HTTPBackend) ValidateWorkflow(ctx context.Context, input []byte) (core.Publication, error) {
	var result core.Publication
	err := b.request(ctx, http.MethodPost, "/api/v1/workflows/validate", json.RawMessage(input), &result)
	return result, err
}

func (b *HTTPBackend) PublishWorkflow(ctx context.Context, input []byte) (core.Publication, error) {
	var result core.Publication
	err := b.request(ctx, http.MethodPost, "/api/v1/workflows/publish", json.RawMessage(input), &result)
	return result, err
}

func sessionPath(id string) string { return "/api/v1/sessions/" + url.PathEscape(id) }

func (b *HTTPBackend) Subscribe(ctx context.Context, id string, after int64) (<-chan StreamItem, func()) {
	ctx, cancel := context.WithCancel(ctx)
	out := make(chan StreamItem, 64)
	go func() {
		defer close(out)
		cursor := after
		backoff := 300 * time.Millisecond
		for ctx.Err() == nil {
			connected := false
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.BaseURL+sessionPath(id)+"/events/stream?after="+strconv.FormatInt(cursor, 10), nil)
			if err == nil {
				resp, requestErr := b.Client.Do(req)
				if requestErr == nil {
					if resp.StatusCode == http.StatusOK {
						connected = true
						backoff = 300 * time.Millisecond
						select {
						case out <- StreamItem{Ready: true}:
						case <-ctx.Done():
							resp.Body.Close()
							return
						}
						cursor = b.readSSE(ctx, resp.Body, cursor, out)
					} else {
						_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
					}
					resp.Body.Close()
				}
			}
			if ctx.Err() != nil {
				return
			}
			if connected {
				select {
				case out <- StreamItem{Error: errors.New("stream disconnected; reconnecting from last committed event")}:
				case <-ctx.Done():
					return
				}
			}
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			if backoff < 5*time.Second {
				backoff *= 2
				if backoff > 5*time.Second {
					backoff = 5 * time.Second
				}
			}
		}
	}()
	return out, cancel
}

func (b *HTTPBackend) readSSE(ctx context.Context, body io.Reader, cursor int64, out chan<- StreamItem) int64 {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var eventName, eventID string
	var data strings.Builder
	deliver := func() bool {
		if data.Len() == 0 {
			eventName, eventID = "", ""
			return true
		}
		payload := strings.TrimSuffix(data.String(), "\n")
		item := StreamItem{}
		switch eventName {
		case "transient":
			var frame core.OutputFrame
			if json.Unmarshal([]byte(payload), &frame) != nil {
				eventName, eventID = "", ""
				data.Reset()
				return true
			}
			item.Output = &frame
		default:
			var event session.Event
			if json.Unmarshal([]byte(payload), &event) != nil {
				eventName, eventID = "", ""
				data.Reset()
				return true
			}
			if event.Seq == 0 && eventID != "" {
				event.Seq, _ = strconv.ParseInt(eventID, 10, 64)
			}
			if event.Seq > cursor {
				cursor = event.Seq
				item.Event = &event
			}
		}
		eventName, eventID = "", ""
		data.Reset()
		if item.Output == nil && item.Event == nil {
			return true
		}
		select {
		case out <- item:
			return true
		case <-ctx.Done():
			return false
		}
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if !deliver() {
				return cursor
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, ok := strings.Cut(line, ":")
		if !ok {
			field, value = line, ""
		} else {
			value = strings.TrimPrefix(value, " ")
		}
		switch field {
		case "event":
			eventName = value
		case "id":
			eventID = value
		case "data":
			data.WriteString(value)
			data.WriteByte('\n')
		}
	}
	return cursor
}
