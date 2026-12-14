package crush

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/google/uuid"
)

const (
	apiBaseURL      = "http://localhost/v1"
	textOnlyPrefix  = "jig-text-v1-"
	maxResponseSize = 1 << 20
)

var (
	// ErrClientRequest indicates a failed or malformed Crush HTTP exchange.
	ErrClientRequest = errors.New("crush: request failed")
	// ErrClientState indicates that an operation does not match this client's
	// prepared session.
	ErrClientState = errors.New("crush: invalid client state")
	// ErrCapability indicates that the server does not expose the required
	// text-only endpoint.
	ErrCapability = errors.New("crush: text-only capability unavailable")
	// ErrWorkspacePath indicates that the opened directory and server workspace
	// do not match.
	ErrWorkspacePath = errors.New("crush: workspace path mismatch")
)

// Client is one host-side Crush connection. A Client has its own client_id
// and may prepare only one workspace session.
type Client struct {
	transport http.RoundTripper
	clientID  string
	newErr    error

	mu        sync.Mutex
	used      bool
	runUsed   bool
	workspace string
	session   string
}

// New creates an independent Crush client using the caller's private-socket
// transport. The caller retains ownership of the transport.
func New(transport http.RoundTripper) *Client {
	id, err := uuid.NewRandom()
	client := &Client{transport: transport}
	if err != nil {
		client.newErr = ErrClientRequest
		return client
	}
	client.clientID = id.String()
	return client
}

// Prepare verifies text-only support, opens the given directory as a Crush
// workspace, and creates a separate Crush session in it.
func (c *Client) Prepare(ctx context.Context, dir string) (string, string, error) {
	if c == nil || c.transport == nil || c.newErr != nil || ctx == nil {
		return "", "", ErrClientRequest
	}
	c.mu.Lock()
	if c.used {
		c.mu.Unlock()
		return "", "", ErrClientState
	}
	c.used = true
	c.mu.Unlock()

	// This capability check must be the first request. An older or unpatched
	// server must not receive workspace or session creation requests.
	if !c.Available(ctx) {
		return "", "", ErrCapability
	}

	path, dirInfo, err := openDirectory(dir)
	if err != nil {
		return "", "", ErrWorkspacePath
	}
	defer dirInfo.file.Close()

	var workspace struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}
	request := struct {
		Path           string `json:"path"`
		ClientID       string `json:"client_id"`
		PermissionMode string `json:"permission_mode"`
	}{
		Path:           path,
		ClientID:       c.clientID,
		PermissionMode: "normal",
	}
	if err := c.jsonRequest(ctx, http.MethodPost, "/workspaces", request, http.StatusOK, &workspace); err != nil {
		return "", "", ErrClientRequest
	}
	if !validID(workspace.ID) || filepath.Clean(workspace.Path) != path || !dirInfo.matches(path) {
		return "", "", ErrWorkspacePath
	}

	var session struct {
		ID string `json:"id"`
	}
	if err := c.jsonRequest(ctx, http.MethodPost, workspacePath(workspace.ID)+"/sessions", map[string]string{
		"title": "Jig workflow",
	}, http.StatusOK, &session); err != nil || !validID(session.ID) {
		return "", "", ErrClientRequest
	}
	if !dirInfo.matches(path) {
		return "", "", ErrWorkspacePath
	}

	c.mu.Lock()
	c.workspace = workspace.ID
	c.session = session.ID
	c.mu.Unlock()
	return workspace.ID, session.ID, nil
}

// Run subscribes to events before submitting a text-only run. Success is
// returned only after VerifyText matches the run_complete event to a durable
// assistant message in the same session.
func (c *Client) Run(ctx context.Context, workspace, session, run, prompt string) (string, error) {
	if c == nil || ctx == nil || c.transport == nil || !validID(workspace) || !validID(session) || !validTextRunID(run) || strings.TrimSpace(prompt) == "" {
		return "", ErrUnconfirmed
	}
	c.mu.Lock()
	if c.workspace != workspace || c.session != session || c.runUsed {
		c.mu.Unlock()
		return "", ErrUnconfirmed
	}
	c.runUsed = true
	c.mu.Unlock()

	query := url.Values{"client_id": []string{c.clientID}}
	stream, err := c.request(ctx, http.MethodGet, workspacePath(workspace)+"/events?"+query.Encode(), nil, "text/event-stream")
	if err != nil {
		return "", ErrUnconfirmed
	}
	defer closeResponse(stream)
	if stream.StatusCode != http.StatusOK {
		return "", ErrUnconfirmed
	}

	if err := c.ensureAgent(ctx, workspace); err != nil {
		return "", ErrUnconfirmed
	}
	body := struct {
		SessionID string `json:"session_id"`
		RunID     string `json:"run_id"`
		Prompt    string `json:"prompt"`
	}{SessionID: session, RunID: run, Prompt: prompt}
	if err := c.jsonRequest(ctx, http.MethodPost, workspacePath(workspace)+"/jig/text-only", body, http.StatusAccepted, nil); err != nil {
		return "", ErrUnconfirmed
	}
	return VerifyText(ctx, c.transport, stream.Body, workspace, session, run)
}

// Cancel requests cancellation of this client's prepared session.
func (c *Client) Cancel(ctx context.Context, workspace, session string) error {
	if c == nil || ctx == nil || c.transport == nil || !validID(workspace) || !validID(session) {
		return ErrClientState
	}
	c.mu.Lock()
	prepared := c.workspace == workspace && c.session == session
	c.mu.Unlock()
	if !prepared {
		return ErrClientState
	}
	resp, err := c.request(ctx, http.MethodPost, workspacePath(workspace)+"/agent/sessions/"+url.PathEscape(session)+"/cancel", []byte("{}"), "application/json")
	if err != nil {
		return ErrUnconfirmed
	}
	closeResponse(resp)
	if resp.StatusCode != http.StatusOK {
		return ErrUnconfirmed
	}
	return nil
}

func (c *Client) ensureAgent(ctx context.Context, workspace string) error {
	resp, err := c.request(ctx, http.MethodGet, workspacePath(workspace)+"/agent", nil, "")
	if err != nil {
		return ErrClientRequest
	}
	if resp.StatusCode != http.StatusOK {
		closeResponse(resp)
		return ErrClientRequest
	}
	var status struct {
		Ready bool `json:"is_ready"`
	}
	err = decodeResponse(resp, &status)
	if err != nil {
		return ErrClientRequest
	}
	if status.Ready {
		return nil
	}
	return c.jsonRequest(ctx, http.MethodPost, workspacePath(workspace)+"/agent/init", map[string]bool{
		"interactive": false,
	}, http.StatusOK, nil)
}

func (c *Client) jsonRequest(ctx context.Context, method, path string, payload any, status int, out any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return ErrClientRequest
	}
	resp, err := c.request(ctx, method, path, data, "application/json")
	if err != nil {
		return ErrClientRequest
	}
	if resp.StatusCode != status {
		closeResponse(resp)
		return ErrClientRequest
	}
	if out == nil {
		closeResponse(resp)
		return nil
	}
	return decodeResponse(resp, out)
}

func (c *Client) request(ctx context.Context, method, path string, body []byte, contentType string) (*http.Response, error) {
	if ctx.Err() != nil {
		return nil, ErrClientRequest
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, apiBaseURL+path, reader)
	if err != nil {
		return nil, ErrClientRequest
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if method == http.MethodGet && strings.Contains(path, "/events?") {
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Cache-Control", "no-cache")
	}
	resp, err := c.transport.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		if resp != nil {
			closeResponse(resp)
		}
		return nil, ErrClientRequest
	}
	return resp, nil
}

func decodeResponse(resp *http.Response, out any) error {
	defer closeResponse(resp)
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil || len(data) > maxResponseSize || json.Unmarshal(data, out) != nil {
		return ErrClientRequest
	}
	return nil
}

func closeResponse(resp *http.Response) {
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
}

func workspacePath(id string) string {
	return "/workspaces/" + url.PathEscape(id)
}

func validTextRunID(id string) bool {
	return strings.HasPrefix(id, textOnlyPrefix) && len(id) > len(textOnlyPrefix) && validID(id)
}

type openedDirectory struct {
	file     *os.File
	info     os.FileInfo
	original string
}

func openDirectory(dir string) (string, openedDirectory, error) {
	if strings.TrimSpace(dir) == "" {
		return "", openedDirectory{}, ErrWorkspacePath
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", openedDirectory{}, ErrWorkspacePath
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", openedDirectory{}, ErrWorkspacePath
	}
	resolved = filepath.Clean(resolved)
	file, err := os.Open(resolved)
	if err != nil {
		return "", openedDirectory{}, ErrWorkspacePath
	}
	info, err := file.Stat()
	if err != nil || !info.IsDir() {
		_ = file.Close()
		return "", openedDirectory{}, ErrWorkspacePath
	}
	return resolved, openedDirectory{file: file, info: info, original: abs}, nil
}

func (d openedDirectory) matches(path string) bool {
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(d.info, current) {
		return false
	}
	resolvedOriginal, err := filepath.EvalSymlinks(d.original)
	return err == nil && filepath.Clean(resolvedOriginal) == path
}
