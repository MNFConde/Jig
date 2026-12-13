package tui_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"path/filepath"
	"strings"
	"testing"

	"jig/core"
	"jig/session"
	"jig/tui"
	"jig/web"
	"jig/workflow"
)

// The adapter must not turn a rejected stale write into a second event.
func TestLocalAndHTTPShareRevisionAndRecoveryContract(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	svc, err := core.Open(ctx, filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	server := httptest.NewServer(web.NewWithWorkDir(svc, dir))
	defer server.Close()
	remote, err := tui.NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	local := tui.LocalBackend{Service: svc}
	for _, b := range []tui.Backend{local, remote} {
		state, err := b.Create(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		next, err := b.Append(ctx, state.ID, state.Revision, "同行为")
		if err != nil || next.Revision <= state.Revision {
			t.Fatalf("append via %T: %v", b, err)
		}
		if _, err := b.Append(ctx, state.ID, state.Revision, "重复提交"); err == nil {
			t.Fatalf("stale revision accepted by %T", b)
		}
		for _, reader := range []tui.Backend{local, remote} {
			got, events, cursor, err := reader.ReadEventBatch(ctx, state.ID, 0)
			if err != nil || got.Revision != next.Revision || got.Status != next.Status || cursor == 0 {
				t.Fatalf("read via %T: %v state=%+v", reader, err, got)
			}
			body, _ := json.Marshal(events)
			if !strings.Contains(string(body), "同行为") || strings.Contains(string(body), "重复提交") {
				t.Fatalf("unexpected events: %s", body)
			}
			failure, err := reader.Failure(ctx, state.ID)
			if err != nil || len(failure.Recovery) != 0 {
				t.Fatalf("unexpected recovery via %T: %v %v", reader, failure.Recovery, err)
			}
		}
	}
}

func TestLocalKeyNeverAppearsInSnapshotOrRemoteSettings(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	const endpoint = "https://example.test/v1"
	const secret = "never-persist-this-sentinel"
	ref, err := core.LocalCredential(endpoint, "temp", secret)
	if err != nil {
		t.Fatal(err)
	}
	defer core.ForgetTemporaryCredential(endpoint, ref)
	var created session.Session
	func() {
		svc, err := core.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()
		local := tui.NewLocalBackend(svc, tui.RuntimeSettings{}, func(model *workflow.ModelConfig) (*workflow.ModelConfig, error) {
			return core.ValidateLocalModel(map[string]string{"model": model.Model, "model-base-url": model.BaseURL, "api-key-env": model.APIKeyEnv})
		})
		if err := local.SetRuntimeModel(ctx, &workflow.ModelConfig{Model: "unit", BaseURL: endpoint, APIKeyEnv: ref}); err != nil {
			t.Fatal(err)
		}
		if err := local.SetRuntimeModel(ctx, &workflow.ModelConfig{Model: "changed", BaseURL: endpoint + "2", APIKeyEnv: ref}); err == nil {
			t.Fatal("key moved to another endpoint")
		}
		created, err = local.Create(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
	}()
	core.ForgetTemporaryCredential(endpoint, ref)
	if _, ok := core.LookupCredential(endpoint, ref); ok {
		t.Fatal("temporary key survived removal")
	}
	svc, err := core.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	// Keep both a live local key and an environment credential available to the client.
	live, err := core.LocalCredential(endpoint, "temp", secret)
	if err != nil {
		t.Fatal(err)
	}
	defer core.ForgetTemporaryCredential(endpoint, live)
	t.Setenv("JIG_API_KEY_ENV", "JIG_CLIENT_TEST_KEY")
	t.Setenv("JIG_CLIENT_TEST_KEY", secret)
	handler := web.NewWithWorkDir(svc, dir)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request, err := httputil.DumpRequest(r, true)
		if err != nil || strings.Contains(string(request), secret) || strings.Contains(string(request), live) {
			t.Error("could not verify that the remote request excludes local credentials")
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	remote, err := tui.NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := any(remote).(tui.RuntimeModelBackend); ok {
		t.Fatal("remote exposes local mutation")
	}
	snapshot, err := remote.Workflow(ctx, created.ID)
	if err != nil || snapshot.Model == nil || snapshot.Model.Model != "unit" || snapshot.Model.APIKeyEnv != ref {
		t.Fatalf("snapshot not retained: %v", err)
	}
	settings, err := remote.RuntimeSettings(ctx)
	if err != nil || !settings.ReadOnly {
		t.Fatalf("remote not read only: %v", err)
	}
	_, events, _, err := remote.ReadEventBatch(ctx, created.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal([]any{snapshot, settings, events})
	if err != nil || strings.Contains(string(body), secret) {
		t.Fatal("unsafe snapshot, settings or event")
	}
}
