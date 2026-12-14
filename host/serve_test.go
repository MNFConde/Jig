//go:build linux || darwin

package host

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jig/host/local"
)

func privateRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "jig-private-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func TestServeRestart(t *testing.T) {
	dir, state := privateRoot(t), privateRoot(t)
	data, err := os.ReadFile("../examples/quickstart.json")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(state, "host.sock")
	stale, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	if err = os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	if clearStale(state) == nil {
		t.Fatal("replaced live endpoint")
	}
	stale.Close()
	old := strings.Repeat("a", 64)
	tokenPath := filepath.Join(state, "token")
	if err = os.WriteFile(tokenPath, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- Serve(ctx, dir, state, filepath.Join(dir, "missing.sock"), data, nil) }()
		var token string
		var tr *http.Transport
		for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
			b, _ := os.ReadFile(tokenPath)
			token = string(b)
			if token != "" && token != old {
				tr, err = local.DialTransport(socket)
				if err == nil {
					break
				}
			}
			select {
			case err := <-done:
				t.Fatal(err)
			case <-time.After(5 * time.Millisecond):
			}
		}
		if tr == nil {
			t.Fatal("host did not start")
		}
		call := func(method, path, key, body string, want int) map[string]string {
			t.Helper()
			r, _ := http.NewRequestWithContext(ctx, method, "http://localhost"+path, strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+key)
			res, err := tr.RoundTrip(r)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			b, _ := io.ReadAll(res.Body)
			if res.StatusCode != want || strings.Contains(string(b), key) {
				t.Fatalf("response %d", res.StatusCode)
			}
			var info map[string]any
			if json.Unmarshal(b, &info) != nil {
				t.Fatal("invalid response")
			}
			out := map[string]string{}
			for k, v := range info {
				out[k], _ = v.(string)
			}
			return out
		}
		call("GET", "/v1/host", old, "", 401)
		info := call("GET", "/v1/host", token, "", 200)
		req, _ := json.Marshal(request{ID: "start", Workspace: info["workspace_id"], Workflow: info["workflow_id"], Task: "task"})
		call("POST", "/v1/start", token, string(req), 503)
		tr.CloseIdleConnections()
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if _, err = os.Lstat(tokenPath); !os.IsNotExist(err) {
			t.Fatal("stale token")
		}
		old = token
	}
}

func TestClearStaleRefusesOtherFiles(t *testing.T) {
	for _, file := range []string{"token", "host.sock"} {
		dir := privateRoot(t)
		name := filepath.Join(dir, file)
		if err := os.WriteFile(name, []byte("unrelated"), 0600); err != nil {
			t.Fatal(err)
		}
		if clearStale(dir) == nil {
			t.Fatal(file)
		}
		if _, err := os.Stat(name); err != nil {
			t.Fatal(err)
		}
	}
}
