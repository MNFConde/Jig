package modeladapter

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jig/workflow"
)

func TestNativeCredentialStoreOptIn(t *testing.T) {
	if os.Getenv("JIG_TEST_NATIVE_CREDENTIALS") != "1" {
		t.Skip("set JIG_TEST_NATIVE_CREDENTIALS=1 to exercise the host credential store")
	}
	if token := os.Getenv("JIG_TEST_KEYRING_REOPEN"); token != "" {
		endpoint := "https://native-credential-" + token + ".invalid/v1"
		ref, err := LocalCredential(endpoint, "load", "")
		value, ok := LookupCredential(endpoint, ref)
		if err != nil || !ok || value != "jig-native-test-"+token {
			t.Fatal("fresh process could not reuse the saved credential")
		}
		return
	}
	var unique [16]byte
	if _, err := rand.Read(unique[:]); err != nil {
		t.Fatal("could not create isolated credential test identity")
	}
	token := hex.EncodeToString(unique[:])
	endpoint := "https://native-credential-" + token + ".invalid/v1"
	secret := "jig-native-test-" + token
	t.Cleanup(func() {
		// Delete is intentionally best-effort: this also cleans up after failures
		// that happened before the first successful write.
		_, _ = LocalCredential(endpoint, "delete", "")
	})

	ref, err := LocalCredential(endpoint, "save", secret)
	if err != nil || ref == "" || strings.Contains(ref, secret) {
		t.Fatal("native credential store could not save an isolated test credential")
	}
	loaded, err := LocalCredential(endpoint, "load", "")
	if err != nil || loaded != ref {
		t.Fatal("native credential store could not find the saved test credential")
	}
	value, ok := LookupCredential(endpoint, loaded)
	if !ok || value != secret {
		t.Fatal("native credential store did not return the saved test value")
	}

	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(t.Context(), binary, "-test.run=^TestNativeCredentialStoreOptIn$", "-test.timeout=30s")
	child.Env = append(os.Environ(), "JIG_TEST_KEYRING_REOPEN="+token)
	if err := child.Run(); err != nil {
		t.Fatalf("native credential reopen: %v", err)
	}

	replacement := "jig-native-replacement-" + token
	if _, err := LocalCredential(endpoint, "save", replacement); err != nil {
		t.Fatal("native credential store could not replace the isolated test credential")
	}
	value, ok = LookupCredential(endpoint, ref)
	if !ok || value != replacement {
		t.Fatal("native credential store did not return the replacement test value")
	}
	if _, err := LocalCredential(endpoint, "delete", ""); err != nil {
		t.Fatal("native credential store could not delete the isolated test credential")
	}
	if _, ok := LookupCredential(endpoint, ref); ok {
		t.Fatal("native credential remained available after deletion")
	}
}

func TestRealModelSmokeOptIn(t *testing.T) {
	if os.Getenv("JIG_REAL_MODEL_SMOKE") != "1" {
		t.Skip("set JIG_REAL_MODEL_SMOKE=1 and the JIG_REAL_MODEL_* variables to call a real model")
	}
	baseURL := os.Getenv("JIG_REAL_MODEL_BASE_URL")
	modelName := os.Getenv("JIG_REAL_MODEL_NAME")
	secret := os.Getenv("JIG_REAL_MODEL_API_KEY")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || !ValidEndpoint(baseURL) {
		t.Fatal("JIG_REAL_MODEL_BASE_URL must be a credential-free HTTPS endpoint without query or fragment")
	}
	if strings.TrimSpace(modelName) == "" || secret == "" {
		t.Fatal("JIG_REAL_MODEL_NAME and JIG_REAL_MODEL_API_KEY are required when real model smoke is enabled")
	}

	guard := &originGuard{scheme: parsed.Scheme, host: parsed.Host, next: http.DefaultTransport}
	oldTransport := http.DefaultTransport
	http.DefaultTransport = guard
	t.Cleanup(func() { http.DefaultTransport = oldTransport })

	var logs strings.Builder
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })

	config := workflow.ModelConfig{
		Model: modelName, BaseURL: baseURL, APIKeyEnv: "JIG_REAL_MODEL_API_KEY", TimeoutMS: 45000,
	}
	snapshot, err := json.Marshal(config)
	if err != nil || strings.Contains(string(snapshot), secret) {
		t.Fatal("real model configuration snapshot contained a credential value")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	response, err := RespondToInput(ctx, config, "What is 2 + 2? Answer briefly.")
	if err != nil {
		t.Fatal("real model smoke request failed; inspect the sanitized model diagnostic")
	}
	if guard.blocked.Load() || guard.requests.Load() == 0 {
		t.Fatal("real model smoke attempted a request outside the configured HTTPS origin")
	}
	if strings.Contains(response, secret) || strings.Contains(logs.String(), secret) {
		t.Fatal("real model smoke exposed the credential in its response or logs")
	}
	var result struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(response), &result) != nil || result.Kind != "conversation" || strings.TrimSpace(result.Text) == "" {
		t.Fatal("real model smoke returned an invalid Jig input response")
	}
}

func TestRealModelSmokeTransportIsLimitedToConfiguredTLSOrigin(t *testing.T) {
	const secret = "guarded-local-model-key"
	t.Setenv("JIG_TEST_GUARDED_MODEL_KEY", secret)
	var redirect atomic.Bool
	var externalRequests atomic.Int32
	external := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		externalRequests.Add(1)
		writeMessage(t, w, `{"kind":"conversation","text":"unexpected"}`)
	}))
	defer external.Close()

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("configured model endpoint did not receive the credential")
		}
		if redirect.Load() {
			http.Redirect(w, r, external.URL+"/v1/chat/completions", http.StatusTemporaryRedirect)
			return
		}
		writeMessage(t, w, `{"kind":"conversation","text":"4"}`)
	}))
	defer server.Close()

	parsed, err := url.Parse(server.URL + "/v1")
	if err != nil {
		t.Fatal("could not parse local TLS model endpoint")
	}
	guard := &originGuard{scheme: parsed.Scheme, host: parsed.Host, next: server.Client().Transport}
	oldTransport := http.DefaultTransport
	http.DefaultTransport = guard
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	config := workflow.ModelConfig{
		Model: "mock", BaseURL: server.URL + "/v1", APIKeyEnv: "JIG_TEST_GUARDED_MODEL_KEY", TimeoutMS: 1000,
	}
	response, err := RespondToInput(t.Context(), config, "What is 2 + 2?")
	if err != nil || !strings.Contains(response, `"text":"4"`) || guard.requests.Load() != 1 {
		t.Fatal("TLS request to the configured model origin did not succeed")
	}
	redirect.Store(true)
	_, err = RespondToInput(t.Context(), config, "What is 2 + 2?")
	if err == nil || !guard.blocked.Load() || externalRequests.Load() != 0 || strings.Contains(err.Error(), secret) {
		t.Fatalf("cross-origin TLS redirect was not blocked safely (blocked=%v external_requests=%d)", guard.blocked.Load(), externalRequests.Load())
	}
}

type originGuard struct {
	scheme   string
	host     string
	next     http.RoundTripper
	blocked  atomic.Bool
	requests atomic.Int32
}

func (g *originGuard) RoundTrip(request *http.Request) (*http.Response, error) {
	if !strings.EqualFold(request.URL.Scheme, g.scheme) || !strings.EqualFold(request.URL.Host, g.host) {
		g.blocked.Store(true)
		return nil, errors.New("real model smoke blocked a request outside the configured HTTPS origin")
	}
	g.requests.Add(1)
	return g.next.RoundTrip(request)
}

var _ http.RoundTripper = (*originGuard)(nil)
