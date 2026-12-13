package tui_test

import (
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"jig/core"
	"jig/session"
	"jig/tui"
	"jig/web"
)

func TestLocalAndHTTPAppendStateAndConflictContractMatch(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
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
	initial, err := local.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	id := initial.ID
	committed, err := remote.Append(ctx, id, initial.Revision, "once")
	if err != nil || committed.Revision != initial.Revision+1 {
		t.Fatalf("append: %+v, %v", committed, err)
	}
	for _, tc := range []struct {
		code     string
		cause    error
		revision int64
		text     string
	}{
		{"conflict", session.ErrConflict, initial.Revision, "stale"},
		{"invalid_request", session.ErrInvalid, committed.Revision, "  "},
	} {
		_, localErr := local.Append(ctx, id, tc.revision, tc.text)
		_, remoteErr := remote.Append(ctx, id, tc.revision, tc.text)
		if !errors.Is(localErr, tc.cause) || remoteErr == nil || !strings.HasPrefix(remoteErr.Error(), tc.code+": ") {
			t.Fatalf("%s: local=%v HTTP=%v", tc.code, localErr, remoteErr)
		}
		for _, backend := range []tui.Backend{local, remote} {
			got, err := backend.Status(ctx, id)
			if err != nil || got.ID != id || got.Revision != committed.Revision || got.Status != committed.Status || got.WorkflowVersion != committed.WorkflowVersion {
				t.Fatalf("%T after %s: %+v, %v", backend, tc.code, got, err)
			}
		}
	}
}
