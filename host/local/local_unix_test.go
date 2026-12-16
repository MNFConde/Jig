//go:build linux || darwin

package local

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListenAuthenticatesAndCleansUp(t *testing.T) {
	parent := socketDir(t)
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "runtime")
	nextCalls := 0
	listener, handler, err := Listen(dir, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nextCalls++
		w.WriteHeader(http.StatusNoContent)
	}))
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("private dir mode = %v, err = %v", modeOf(info), err)
	}
	socketPath := filepath.Join(dir, SocketFileName)
	tokenPath := filepath.Join(dir, TokenFileName)
	socketInfo, err := os.Lstat(socketPath)
	if err != nil {
		t.Fatal(err)
	}
	if socketInfo.Mode()&os.ModeSocket == 0 || socketInfo.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %v", socketInfo.Mode())
	}
	token, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := hex.DecodeString(string(token))
	if err != nil || len(decoded) != 32 {
		t.Fatalf("token must encode 32 random bytes; length=%d err=%v", len(decoded), err)
	}
	tokenInfo, err := os.Lstat(tokenPath)
	if err != nil || tokenInfo.Mode().Perm() != 0o600 {
		t.Fatalf("token mode = %v, err = %v", modeOf(tokenInfo), err)
	}

	valid := httptest.NewRequest(http.MethodGet, "http://localhost/v1/host", nil)
	valid.Header.Set("Authorization", "Bearer "+string(token))
	validResponse := httptest.NewRecorder()
	handler.ServeHTTP(validResponse, valid)
	if validResponse.Code != http.StatusNoContent || nextCalls != 1 {
		t.Fatalf("valid bearer: status=%d handler calls=%d", validResponse.Code, nextCalls)
	}

	for _, setup := range []func(*http.Request){
		func(*http.Request) {},
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer incorrect") },
		func(r *http.Request) {
			r.Header.Add("Authorization", "Bearer "+string(token))
			r.Header.Add("Authorization", "Bearer duplicate")
		},
	} {
		request := httptest.NewRequest(http.MethodGet, "http://localhost/v1/host", nil)
		setup(request)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized || nextCalls != 1 {
			t.Fatalf("invalid bearer: status=%d handler calls=%d", response.Code, nextCalls)
		}
		var body struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Code != "unauthorized" || body.Message == "" || strings.Contains(response.Body.String(), string(token)) {
			t.Fatalf("unauthorized response = %s", response.Body.String())
		}
	}

	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	for _, path := range []string{socketPath, tokenPath} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("close left %q behind: %v", path, err)
		}
	}
}

func TestValidateDirRequiresPrivateDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDir(dir); err != nil {
		t.Fatalf("ValidateDir(private dir) error = %v", err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDir(dir); err == nil {
		t.Fatal("ValidateDir accepted a directory that is not mode 0700")
	}
}

func TestListenRejectsInsecureDirectories(t *testing.T) {
	t.Run("untrusted parent", func(t *testing.T) {
		parent := t.TempDir()
		if err := os.Chmod(parent, 0o777); err != nil {
			t.Fatal(err)
		}
		_, _, err := Listen(filepath.Join(parent, "runtime"), http.NotFoundHandler())
		if err == nil {
			t.Fatal("Listen accepted a world-writable parent")
		}
	})

	t.Run("private directory mode", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "runtime")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		_, _, err := Listen(dir, http.NotFoundHandler())
		if err == nil {
			t.Fatal("Listen accepted a directory that is not mode 0700")
		}
	})

	t.Run("symlink directory", func(t *testing.T) {
		target := t.TempDir()
		link := filepath.Join(t.TempDir(), "runtime-link")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		_, _, err := Listen(link, http.NotFoundHandler())
		if err == nil {
			t.Fatal("Listen accepted a symlink directory")
		}
	})
}

func TestDialTransportUsesOnlyValidatedUnixSocket(t *testing.T) {
	dir := socketDir(t)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(dir, "crush.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		listener.Close()
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "unix-only")
	})}
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		if err := <-serveDone; err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			t.Errorf("Serve() error = %v", err)
		}
	})

	transport, err := DialTransport(socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	response, err := client.Get("http://localhost/v1/health")
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(response.Body)
	response.Body.Close()
	if readErr != nil || response.StatusCode != http.StatusOK || string(body) != "unix-only" {
		t.Fatalf("response: status=%d body=%q err=%v", response.StatusCode, body, readErr)
	}

	conn, err := transport.DialContext(context.Background(), "tcp", "127.0.0.1:1")
	if err != nil {
		t.Fatalf("custom dialer did not use the Unix socket: %v", err)
	}
	if conn.RemoteAddr().Network() != "unix" {
		t.Fatalf("dialer used %q, want unix", conn.RemoteAddr().Network())
	}
	conn.Close()
	if _, err := transport.DialContext(context.Background(), "unix", socketPath); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("non-HTTP dial network error = %v, want ErrUnavailable", err)
	}
}

func TestDialTransportRejectsSymlinkAndUnprivateDirectory(t *testing.T) {
	dir := socketDir(t)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(dir, "crush.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socketPath, 0o600); err != nil {
		t.Fatal(err)
	}
	symlink := filepath.Join(dir, "crush-link.sock")
	if err := os.Symlink(socketPath, symlink); err != nil {
		t.Fatal(err)
	}
	if _, err := DialTransport(symlink); err == nil {
		t.Fatal("DialTransport accepted a symlink socket")
	}

	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := DialTransport(socketPath); err == nil {
		t.Fatal("DialTransport accepted a socket outside a private directory")
	}
}

func modeOf(info os.FileInfo) os.FileMode {
	if info == nil {
		return 0
	}
	return info.Mode()
}

// A test name under macOS TMPDIR can exceed sockaddr_un.sun_path.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "jig-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// A timeline receipt is not a substitute for the transport credential.
// Verify the outer authentication boundary without creating a listener.
func TestTimelineRequiresSingleBearer(t *testing.T) {
	const token = "test-only"
	const receipt = "private-start-id"
	calls := 0
	handler := bearerHandler(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		data, err := io.ReadAll(r.Body)
		if err != nil || !strings.Contains(string(data), receipt) {
			t.Fatal("authorized body lost", err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	good := "Bearer " + token
	for _, auth := range [][]string{nil, {"Basic " + token}, {"Bearer  " + token}, {good, good}, {good}} {
		r := httptest.NewRequest(http.MethodPost, "/v1/sessions/example/timeline", strings.NewReader(`{"start_id":"`+receipt+`"}`))
		for _, value := range auth {
			r.Header.Add("Authorization", value)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if len(auth) == 1 && auth[0] == good {
			if w.Code != http.StatusOK || calls != 1 {
				t.Fatal("valid credential rejected", w.Code, calls)
			}
			continue
		}
		if w.Code != http.StatusUnauthorized || calls != 0 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("WWW-Authenticate") != "Bearer" || strings.Contains(w.Body.String(), receipt) || strings.Contains(w.Body.String(), token) {
			t.Fatal("receipt authorized or exposed", w.Code, w.Header(), w.Body)
		}
	}
}
