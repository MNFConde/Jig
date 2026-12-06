package web

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"testing/fstest"
)

func editorRequest(handler http.Handler, method, target, host, origin, contentType, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = host
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	return response
}

func TestEditorLeaseLifecycleAndOrigin(t *testing.T) {
	assets := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("editor")}}
	editor := NewEditor(nil, assets)
	handler := editor.Handler()
	const host = "127.0.0.1:9001"
	const origin = "http://127.0.0.1:9001"

	if got := editorRequest(handler, http.MethodGet, "/", host, origin, "", ""); got.Code != http.StatusOK || got.Body.String() != "editor" {
		t.Fatalf("static root response = %d %q", got.Code, got.Body.String())
	}
	if got := editorRequest(handler, http.MethodPost, "/api/v1/editor/leases", host, "http://evil.test", "application/json", "{}"); got.Code != http.StatusBadRequest {
		t.Fatalf("cross-origin lease create status = %d", got.Code)
	}
	if got := editorRequest(handler, http.MethodPost, "/api/v1/editor/leases", host, "", "application/json", "{}"); got.Code != http.StatusBadRequest {
		t.Fatalf("origin-less lease create status = %d", got.Code)
	}
	if got := editorRequest(handler, http.MethodPost, "/api/v1/editor/leases", host, origin, "text/plain", "{}"); got.Code != http.StatusBadRequest {
		t.Fatalf("text/plain create status = %d", got.Code)
	}
	created := editorRequest(handler, http.MethodPost, "/api/v1/editor/leases", host, origin, "application/json", "{}")
	if created.Code != http.StatusCreated {
		t.Fatalf("create lease status = %d body=%s", created.Code, created.Body.String())
	}
	var response struct {
		LeaseID string `json:"lease_id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &response); err != nil || response.LeaseID == "" {
		t.Fatalf("lease response = %+v, err=%v", response, err)
	}
	if editor.LeaseCount() != 1 {
		t.Fatalf("lease count after create = %d", editor.LeaseCount())
	}
	base := "/api/v1/editor/leases/" + response.LeaseID
	if got := editorRequest(handler, http.MethodPost, base+"/heartbeat", host, origin, "application/json", "{}"); got.Code != http.StatusNoContent {
		t.Fatalf("heartbeat status = %d body=%s", got.Code, got.Body.String())
	}
	if got := editorRequest(handler, http.MethodPost, base+"/release", host, origin, "text/plain;charset=UTF-8", ""); got.Code != http.StatusNoContent {
		t.Fatalf("beacon release status = %d body=%s", got.Code, got.Body.String())
	}
	if editor.LeaseCount() != 0 {
		t.Fatalf("lease count after release = %d", editor.LeaseCount())
	}
	if got := editorRequest(handler, http.MethodPost, "/api/v1/sessions", host, origin, "application/json", "{}"); got.Code != http.StatusNotFound {
		t.Fatalf("session route on editor server status = %d", got.Code)
	}
}

func TestEditorHeartbeatRejectsExpiredMissingAndMalformedLeases(t *testing.T) {
	editor := NewEditor(nil, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("editor")}})
	handler := editor.Handler()
	const host = "127.0.0.1:9002"
	const origin = "http://127.0.0.1:9002"

	if got := editorRequest(handler, http.MethodGet, "/api/v1/editor/leases/missing/heartbeat", host, origin, "application/json", "{}"); got.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET heartbeat status = %d", got.Code)
	}
	if got := editorRequest(handler, http.MethodPost, "/api/v1/editor/leases/missing/heartbeat", host, origin, "application/json", `{"unexpected":true}`); got.Code != http.StatusBadRequest {
		t.Fatalf("malformed heartbeat body status = %d", got.Code)
	}
	if got := editorRequest(handler, http.MethodPost, "/api/v1/editor/leases/missing/heartbeat", host, origin, "application/json", "{}"); got.Code != http.StatusNotFound {
		t.Fatalf("missing heartbeat lease status = %d", got.Code)
	}
	editor.leases.mu.Lock()
	editor.leases.active["expired"] = time.Now().Add(-leaseTTL - time.Second)
	editor.leases.mu.Unlock()
	if got := editorRequest(handler, http.MethodPost, "/api/v1/editor/leases/expired/heartbeat", host, origin, "application/json", "{}"); got.Code != http.StatusNotFound {
		t.Fatalf("expired heartbeat lease status = %d", got.Code)
	}
}

func TestEditorReleaseClosesAfterGraceAndNewLeaseCancels(t *testing.T) {
	leases := newEditorLeases()
	now := time.Now()
	if !leases.create("one", now) || !leases.create("two", now) {
		t.Fatal("failed to register leases")
	}
	leases.release("one", now)
	leases.mu.Lock()
	leaseCount := len(leases.active)
	leases.mu.Unlock()
	if leaseCount != 1 {
		t.Fatal("releasing one page removed the other page")
	}
	leases.release("two", now)
	if !leases.create("three", now.Add(time.Second)) {
		t.Fatal("new page should cancel the active close grace period")
	}
	leases.release("three", time.Now())
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	leases.Wait(ctx.Done())
	elapsed := time.Since(start)
	if elapsed < activeCloseLag-150*time.Millisecond || elapsed > activeCloseLag+500*time.Millisecond {
		t.Fatalf("active release shutdown elapsed %s", elapsed)
	}
	leases.mu.Lock()
	closing := leases.closing
	leases.mu.Unlock()
	if !closing {
		t.Fatal("idle shutdown did not reject new leases")
	}
	if leases.create("late", time.Now()) {
		t.Fatal("closing service accepted a lease")
	}
}

func TestEditorExpiredLeaseAndStartupAreBounded(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setup   func(*editorLeases)
		maxWait time.Duration
	}{
		{name: "expired page", setup: func(l *editorLeases) { l.active["old"] = time.Now().Add(-leaseTTL - time.Second); l.hadLease = true }, maxWait: time.Second},
		{name: "page near expiry", setup: func(l *editorLeases) {
			l.active["near-expiry"] = time.Now().Add(-leaseTTL + 100*time.Millisecond)
			l.hadLease = true
		}, maxWait: 700 * time.Millisecond},
		{name: "never opened", setup: func(l *editorLeases) { l.startedAt = time.Now().Add(-startupGrace - time.Second) }, maxWait: time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leases := newEditorLeases()
			tc.setup(leases)
			start := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			leases.Wait(ctx.Done())
			if elapsed := time.Since(start); elapsed > tc.maxWait {
				t.Fatalf("bounded idle wait took %s", elapsed)
			}
		})
	}
}

func TestEditorHTTPServerStopsWithinActiveCloseBound(t *testing.T) {
	editor := NewEditor(nil, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("editor")}})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: editor.Handler()}
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(listener) }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		editor.WaitForIdle(ctx.Done())
		if ctx.Err() == nil {
			shutdownCtx, stop := context.WithTimeout(context.Background(), time.Second)
			defer stop()
			if err := server.Shutdown(shutdownCtx); err != nil {
				_ = server.Close()
			}
		}
	}()
	base := "http://" + listener.Addr().String()
	client := &http.Client{Timeout: time.Second}
	post := func(route, contentType, body string) *http.Response {
		req, err := http.NewRequest(http.MethodPost, base+route, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", base)
		req.Header.Set("Content-Type", contentType)
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	created := post("/api/v1/editor/leases", "application/json", "{}")
	var lease struct {
		LeaseID string `json:"lease_id"`
	}
	if err := json.NewDecoder(created.Body).Decode(&lease); err != nil {
		t.Fatal(err)
	}
	created.Body.Close()
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("lease create status = %d", created.StatusCode)
	}
	releaseStart := time.Now()
	released := post("/api/v1/editor/leases/"+lease.LeaseID+"/release", "text/plain;charset=UTF-8", "")
	released.Body.Close()
	if released.StatusCode != http.StatusNoContent {
		t.Fatalf("lease release status = %d", released.StatusCode)
	}
	select {
	case err := <-serveDone:
		elapsed := time.Since(releaseStart)
		if err != http.ErrServerClosed {
			t.Fatalf("Serve result = %v", err)
		}
		if elapsed >= 2*time.Second {
			t.Fatalf("listener stopped after %s, want under 2 seconds", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("editor listener remained open for 2 seconds after last page released")
	}
	<-shutdownDone
}

func TestEditorStaticPathsStayWithinAssets(t *testing.T) {
	assets := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("shell")}, "assets/app.js": &fstest.MapFile{Data: []byte("app")}}
	editor := NewEditor(nil, assets)
	handler := editor.Handler()
	if got := editorRequest(handler, http.MethodGet, "/assets/app.js", "localhost:8080", "http://localhost:8080", "", ""); got.Code != http.StatusOK || got.Body.String() != "app" {
		t.Fatalf("asset response = %d %q", got.Code, got.Body.String())
	}
	if got := editorRequest(handler, http.MethodGet, "/../secret", "localhost:8080", "http://localhost:8080", "", ""); got.Code != http.StatusTemporaryRedirect {
		t.Fatalf("traversal path response = %d %q", got.Code, got.Body.String())
	}
	if got := editorRequest(handler, http.MethodGet, "/workflow/custom", "localhost:8080", "http://localhost:8080", "", ""); got.Code != http.StatusOK || got.Body.String() != "shell" {
		t.Fatalf("extensionless app route response = %d %q", got.Code, got.Body.String())
	}
	if got := editorRequest(handler, http.MethodGet, "/assets/missing.js", "localhost:8080", "http://localhost:8080", "", ""); got.Code != http.StatusNotFound {
		t.Fatalf("missing asset response = %d", got.Code)
	}
	if got := editorRequest(handler, http.MethodPost, "/assets/app.js", "localhost:8080", "http://localhost:8080", "", ""); got.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST asset response = %d", got.Code)
	}
	if got := editorRequest(handler, http.MethodHead, "/assets/app.js", "localhost:8080", "http://localhost:8080", "", ""); got.Code != http.StatusOK {
		t.Fatalf("HEAD asset response = %d", got.Code)
	}
}
