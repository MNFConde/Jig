package tui

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"

	"sync/atomic"
	"testing"

	"jig/core"
	"jig/session"
	"jig/web"
)

func TestHTTPWriteErrorSnapshots(t *testing.T) {
	const snapshot = `,"session":{"session_id":"s","revision":5,"checkpoint_id":"cp","workflow_version":"v","status":"pending_confirmation","diagnostic":"check result"}`
	for _, tc := range []struct {
		name        string
		status      int
		code, extra string
		accept      bool
	}{
		{"pending", 409, "pending_confirmation", snapshot, true},
		{"conflict", 409, "conflict", snapshot, true},
		{"legacy", 422, "execution_error", "", false},
		{"internal", 500, "internal_error", snapshot, false},
		{"foreign", 409, "conflict", `,"session":{"session_id":"other","revision":8,"status":"ready"}`, false},
		{"older", 409, "conflict", `,"session":{"session_id":"s","revision":3,"status":"ready"}`, false},
		{"partial", 422, "execution_error", `,"session":{"session_id":"s","revision":5,"status":"ready","checkpoint_id":1}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"error":{"code":%q,"message":"safe"}%s}`, tc.code, tc.extra)
			}))
			defer server.Close()
			b, err := NewHTTPBackend(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			check := func(state session.Session, err error) {
				t.Helper()
				api, ok := errors.AsType[*httpAPIError](err)
				if !ok || api.Status != tc.status || api.Code != tc.code || api.Message != "safe" {
					t.Fatalf("error=%#v", err)
				}
				want := session.Session{}
				if tc.accept {
					want = session.Session{ID: "s", Revision: 5, CheckpointID: "cp", WorkflowVersion: "v", Status: "pending_confirmation", Diagnostic: "check result"}
				}
				if state != want {
					t.Fatalf("state=%+v want %+v", state, want)
				}
			}
			ctx := t.Context()
			check(b.Advance(ctx, "s", 4))
			check(b.Retry(ctx, "s", 4, "key"))
			check(b.Confirm(ctx, "s", 4, "key", []byte("{}")))
			check(b.Append(ctx, "s", 4, "message"))
			input, err := b.Input(ctx, "s", 4, "hello", "task")
			check(input.Session, err)
		})
	}
}

func TestHTTPFailureReconciliation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	service, err := core.Open(ctx, filepath.Join(dir, "demo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	local := LocalBackend{Service: service}
	api := web.New(service)
	const diagnostic = "模拟失败：这是预设演示，请用 /retry 授权后再 /continue。"
	for _, mode := range []string{"local", "http", "legacy", "late"} {
		t.Run(mode, func(t *testing.T) {
			demo, err := local.CreateDemo(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			input, err := service.Input(ctx, demo.ID, demo.Revision, "模拟失败", core.InputTask)
			if err != nil {
				t.Fatal(err)
			}
			paused, err := local.Advance(ctx, demo.ID, input.Session.Revision)
			if err != nil {
				t.Fatal(err)
			}
			var writes, reads atomic.Int32
			var backend Backend = local
			if mode != "local" {
				backend = interruptedHTTPBackend(t, api, demo.ID, mode == "legacy", &writes, &reads)
			}
			m := model{ctx: ctx, state: paused, backend: backend, cursor: 1}
			cmd := m.submit("/continue")
			if cmd == nil {
				t.Fatal(m.status)
			}
			response := cmd()
			if mode == "late" {
				m.state.Revision += 2
				m.state.Status = "completed"
			}
			_, read := m.Update(response)
			if read == nil || !m.requireRefresh || m.cursor != 1 || len(m.diagnosis.Recovery) > 0 {
				t.Fatalf("before refresh: %+v status=%s", m.state, m.status)
			}
			if mode == "late" {
				defer m.stopRefresh()
				if m.state.Revision != paused.Revision+2 || m.state.Status != "completed" {
					t.Fatalf("late response replaced %+v", m.state)
				}
				return
			}
			if mode != "local" {
				m.Update(read())
				if !m.requireRefresh || m.cursor != 1 || m.submit("/retry") != nil {
					t.Fatalf("offline status: %+v", m.state)
				}
				if mode == "legacy" {
					if m.state != paused {
						t.Fatalf("lost previous state: %+v", m.state)
					}
				} else if m.state.Status != "failed" || m.state.Revision != paused.Revision+1 || m.state.Diagnostic != diagnostic {
					t.Fatalf("lost failure: %+v", m.state)
				}
				read = m.submit("/status")
				if read == nil {
					t.Fatal(m.status)
				}
			} else {
				if m.state.Diagnostic != diagnostic {
					t.Fatalf("local diagnostic=%q", m.state.Diagnostic)
				}
			}
			_, diagnose := m.Update(read())
			if diagnose == nil {
				t.Fatalf("no diagnosis: %s", m.status)
			}
			m.Update(diagnose())
			if m.state.Status != "failed" || m.state.Revision != paused.Revision+1 || m.cursor <= 1 || !hasRecovery(m.diagnosis.Recovery, "retry") || m.requireRefresh {
				t.Fatalf("state=%+v status=%s recovery=%v", m.state, m.status, m.diagnosis.Recovery)
			}
			if mode != "local" && (writes.Load() != 1 || reads.Load() != 2) {
				t.Fatalf("writes=%d reads=%d", writes.Load(), reads.Load())
			}
		})
	}
}

func interruptedHTTPBackend(t *testing.T, api http.Handler, id string, legacy bool, writes, reads *atomic.Int32) *HTTPBackend {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case sessionPath(id) + "/step":
			writes.Add(1)
			if legacy {
				recorder := httptest.NewRecorder()
				api.ServeHTTP(recorder, r)
				w.WriteHeader(recorder.Code)
				fmt.Fprint(w, `{"error":{"code":"execution_error","message":"failed"}}`)
				return
			}
		case sessionPath(id) + "/events":
			if reads.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		api.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	backend, err := NewHTTPBackend(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return backend
}
