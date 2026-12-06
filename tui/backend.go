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
type WorkflowBackend interface {
	ActiveWorkflow(context.Context) (workflow.Definition, error)
	ValidateWorkflow(context.Context, []byte) (core.Publication, error)
	PublishWorkflow(context.Context, []byte) (core.Publication, error)
}

type LocalBackend struct{ Service *core.Service }

func (b LocalBackend) ListSessions(ctx context.Context, limit int, cursor string) (session.SessionPage, error) {
	return b.Service.ListSessions(ctx, limit, cursor)
}
func (b LocalBackend) RecentSessions(ctx context.Context) ([]session.Session, error) {
	return b.Service.RecentSessions(ctx)
}
func (b LocalBackend) Create(ctx context.Context, workDir string) (session.Session, error) {
	return b.Service.Create(ctx, workDir)
}
func (b LocalBackend) Status(ctx context.Context, id string) (session.Session, error) {
	return b.Service.Status(ctx, id)
}
func (b LocalBackend) Append(ctx context.Context, id string, revision int64, text string) (session.Session, error) {
	return b.Service.Append(ctx, id, revision, text)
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
	BaseURL string
	Client  *http.Client
}

func (*HTTPBackend) Remote() bool { return true }

func NewHTTPBackend(base string) (*HTTPBackend, error) {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("server URL must be an absolute http(s) URL without credentials, query, or fragment")
	}
	return &HTTPBackend{BaseURL: strings.TrimRight(base, "/"), Client: &http.Client{Timeout: 0}}, nil
}

type apiState struct {
	SessionID       string `json:"session_id"`
	Revision        int64  `json:"revision"`
	CheckpointID    string `json:"checkpoint_id"`
	WorkflowVersion string `json:"workflow_version"`
	Status          string `json:"status"`
	Diagnostic      string `json:"diagnostic,omitempty"`
}

func (r apiState) session() session.Session {
	return session.Session{ID: r.SessionID, Revision: r.Revision, CheckpointID: r.CheckpointID, WorkflowVersion: r.WorkflowVersion, Status: r.Status, Diagnostic: r.Diagnostic}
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
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&failure)
		message := failure.Error.Message
		if message == "" {
			message = resp.Status
		}
		return fmt.Errorf("%s: %s", failure.Error.Code, message)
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
func (b *HTTPBackend) Append(ctx context.Context, id string, revision int64, text string) (session.Session, error) {
	var result apiState
	err := b.request(ctx, http.MethodPost, sessionPath(id)+"/messages", map[string]any{"revision": revision, "text": text}, &result)
	return result.session(), err
}
func (b *HTTPBackend) Advance(ctx context.Context, id string, revision int64) (session.Session, error) {
	var result apiState
	err := b.request(ctx, http.MethodPost, sessionPath(id)+"/step", map[string]int64{"revision": revision}, &result)
	return result.session(), err
}
func (b *HTTPBackend) Confirm(ctx context.Context, id string, revision int64, action string, resultJSON []byte) (session.Session, error) {
	var result apiState
	body := struct {
		Revision int64           `json:"revision"`
		Action   string          `json:"action"`
		Result   json.RawMessage `json:"result"`
	}{revision, action, json.RawMessage(resultJSON)}
	err := b.request(ctx, http.MethodPost, sessionPath(id)+"/confirm", body, &result)
	return result.session(), err
}
func (b *HTTPBackend) Retry(ctx context.Context, id string, revision int64, action string) (session.Session, error) {
	var result apiState
	err := b.request(ctx, http.MethodPost, sessionPath(id)+"/retry", map[string]any{"revision": revision, "action": action}, &result)
	return result.session(), err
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
