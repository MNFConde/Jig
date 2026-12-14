//go:build linux || darwin

package jigwire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type endpoint struct {
	state     string
	workspace string
	socket    string
	server    *http.Server
	requests  atomic.Int32
	redirects atomic.Int32
	drops     atomic.Int32
}

func newEndpoint(t *testing.T, change func(*hostInfo)) *endpoint {
	t.Helper()
	base := shortTempDir(t)
	workspace := filepath.Join(base, "workspace")
	state := filepath.Join(base, "state")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(workspace)
	if err != nil {
		t.Fatal(err)
	}
	id, ok := workspaceID(workspace, info)
	if !ok {
		t.Fatal("workspace identity is unavailable")
	}
	host := hostInfo{
		ProtocolVersion: 1,
		WorkspaceID:     id,
		Path:            workspace,
		WorkflowID:      "workflow-v1",
		Capabilities:    []string{"interactive", "text-only"},
	}
	if change != nil {
		change(&host)
	}
	data, err := json.Marshal(host)
	if err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(state, hostTokenName)
	if err := os.WriteFile(tokenPath, []byte(testToken), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tokenPath, 0o600); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(state, hostSocketName)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen on short local socket path %q: %v", socket, err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		listener.Close()
		t.Fatal(err)
	}
	e := &endpoint{state: state, workspace: workspace, socket: socket}
	e.server = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"private token leaked"}`))
			return
		}
		switch r.URL.Path {
		case "/v1/host":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(data)
		case "/v1/write":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/error":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"message":"private server detail"}`))
		case "/v1/redirect":
			http.Redirect(w, r, "/v1/redirect-target", http.StatusFound)
		case "/v1/redirect-target":
			e.redirects.Add(1)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/drop":
			e.drops.Add(1)
			conn, _, hijackErr := w.(http.Hijacker).Hijack()
			if hijackErr == nil {
				_ = conn.Close()
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	go func() { _ = e.server.Serve(listener) }()
	t.Cleanup(func() {
		ctx, cancel := contextWithTimeout()
		defer cancel()
		_ = e.server.Shutdown(ctx)
		_ = listener.Close()
		_ = os.Remove(socket)
	})
	return e
}

func contextWithTimeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), time.Second)
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	root := os.TempDir()
	if runtime.GOOS == "darwin" {
		root = "/tmp"
		resolved, err := filepath.EvalSymlinks(root)
		if err == nil {
			root = resolved
		}
	}
	dir, err := os.MkdirTemp(root, "jw-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestConnectAndDo(t *testing.T) {
	e := newEndpoint(t, nil)
	c, err := Connect(e.state, e.workspace)
	if err != nil {
		t.Fatal(err)
	}
	if c.WorkspaceID == "" || c.WorkflowID != "workflow-v1" {
		t.Fatalf("client binding = (%q, %q)", c.WorkspaceID, c.WorkflowID)
	}
	var out struct {
		OK bool `json:"ok"`
	}
	if err := c.Do(http.MethodPost, "/v1/write?workspace_id="+url.QueryEscape(c.WorkspaceID), map[string]string{"task": "hello"}, &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK {
		t.Fatalf("response = %+v", out)
	}
}

func TestConnectRejectsInvalidHostBinding(t *testing.T) {
	cases := []struct {
		name   string
		change func(*hostInfo)
		want   string
	}{
		{"protocol", func(h *hostInfo) { h.ProtocolVersion = 2 }, "protocol version"},
		{"workspace id", func(h *hostInfo) { h.WorkspaceID = strings.Repeat("0", 64) }, "workspace does not match"},
		{"workspace path", func(h *hostInfo) { h.Path = "/tmp/other-workspace" }, "workspace does not match"},
		{"interactive capability", func(h *hostInfo) { h.Capabilities = []string{"text-only"} }, "interactive capability"},
		{"workflow version", func(h *hostInfo) { h.WorkflowID = "" }, "workflow version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpoint(t, tc.change)
			_, err := Connect(e.state, e.workspace)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "HTTP 200") {
				t.Fatalf("Connect error = %v, want %q with HTTP status", err, tc.want)
			}
		})
	}
}

func TestConnectRequiresAbsolutePrivatePaths(t *testing.T) {
	e := newEndpoint(t, nil)
	if _, err := Connect("state", e.workspace); err == nil || !strings.Contains(err.Error(), "absolute private directory") {
		t.Fatalf("relative state error = %v", err)
	}
	if _, err := Connect(e.state, "workspace"); err == nil || !strings.Contains(err.Error(), "absolute local directory") {
		t.Fatalf("relative workspace error = %v", err)
	}
	if err := os.Chmod(e.state, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Connect(e.state, e.workspace); err == nil || !strings.Contains(err.Error(), "absolute private directory") {
		t.Fatalf("non-private state error = %v", err)
	}
}

func TestConnectRejectsInvalidTokenAndSocket(t *testing.T) {
	t.Run("token mode", func(t *testing.T) {
		e := newEndpoint(t, nil)
		if err := os.Chmod(filepath.Join(e.state, hostTokenName), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Connect(e.state, e.workspace); err == nil || !strings.Contains(err.Error(), "token is invalid") {
			t.Fatalf("token mode error = %v", err)
		}
	})
	t.Run("token newline", func(t *testing.T) {
		e := newEndpoint(t, nil)
		path := filepath.Join(e.state, hostTokenName)
		if err := os.WriteFile(path, []byte(testToken+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Connect(e.state, e.workspace); err == nil || !strings.Contains(err.Error(), "token is invalid") {
			t.Fatalf("token newline error = %v", err)
		}
	})
	t.Run("socket mode", func(t *testing.T) {
		e := newEndpoint(t, nil)
		if err := os.Chmod(e.socket, 0o660); err != nil {
			t.Fatal(err)
		}
		if _, err := Connect(e.state, e.workspace); err == nil || !strings.Contains(err.Error(), "socket is invalid") {
			t.Fatalf("socket mode error = %v", err)
		}
	})
	t.Run("socket owner", func(t *testing.T) {
		e := newEndpoint(t, nil)
		if err := os.Chown(e.socket, os.Geteuid()+1, -1); err != nil {
			t.Skipf("cannot change socket owner: %v", err)
		}
		if _, err := Connect(e.state, e.workspace); err == nil || !strings.Contains(err.Error(), "socket is invalid") {
			t.Fatalf("socket owner error = %v", err)
		}
	})
}

func TestDoUsesSafeHTTPFailuresAndDoesNotRedirectOrRetry(t *testing.T) {
	e := newEndpoint(t, nil)
	c, err := Connect(e.state, e.workspace)
	if err != nil {
		t.Fatal(err)
	}
	err = c.Do(http.MethodGet, "/v1/error", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 409") || strings.Contains(err.Error(), "private server detail") {
		t.Fatalf("safe HTTP error = %v", err)
	}
	err = c.Do(http.MethodGet, "/v1/redirect", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") || e.redirects.Load() != 0 {
		t.Fatalf("redirect error = %v, followed=%d", err, e.redirects.Load())
	}
	if err = c.Do(http.MethodGet, "/v1/drop", nil, nil); err == nil || e.drops.Load() != 1 {
		t.Fatalf("connection loss error = %v, attempts=%d", err, e.drops.Load())
	}
}

func TestDoRejectsPathsOutsideV1(t *testing.T) {
	e := newEndpoint(t, nil)
	c, err := Connect(e.state, e.workspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", "/v2/host", "https://example.test/v1/host", "//example.test/v1/host", "/v1/host#fragment"} {
		if err := c.Do(http.MethodGet, path, nil, nil); err == nil || !strings.Contains(err.Error(), "path is invalid") {
			t.Errorf("Do(%q) error = %v", path, err)
		}
	}
}

func TestConnectRejectsForeignTokenOwnerWhenChownIsAvailable(t *testing.T) {
	e := newEndpoint(t, nil)
	path := filepath.Join(e.state, hostTokenName)
	if err := os.Chown(path, os.Geteuid()+1, -1); err != nil {
		t.Skipf("cannot change token owner: %v", err)
	}
	if _, err := Connect(e.state, e.workspace); err == nil || !strings.Contains(err.Error(), "token is invalid") {
		t.Fatalf("foreign token owner error = %v", err)
	}
}

func TestConnectRequiresStateOutsideWorkspace(t *testing.T) {
	e := newEndpoint(t, nil)
	state := filepath.Join(e.workspace, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Connect(state, e.workspace); err == nil || !strings.Contains(err.Error(), "outside the workspace") {
		t.Fatalf("workspace state error = %v", err)
	}
}

func TestConnectErrorDoesNotExposeLocalPaths(t *testing.T) {
	missing := filepath.Join(os.TempDir(), fmt.Sprintf("jig-missing-%d", time.Now().UnixNano()))
	_, err := Connect(missing, missing)
	if err == nil || strings.Contains(err.Error(), missing) || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unsafe error = %v", err)
	}
}
