package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCreateSessionResolvesWorkdirOnServer(t *testing.T) {
	svc, handler := testAPI(t)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	relative, relativeErr := filepath.Rel(cwd, target)
	for _, tc := range []struct {
		name, input, target string
		omit, invalid       bool
	}{
		{name: "omitted", omit: true, target: cwd},
		{name: "configured default", omit: true, target: target},
		{name: "relative", input: relative, target: target},
		{name: "missing", input: filepath.Join(target, "does-not-exist"), invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "relative" && relativeErr != nil {
				t.Skipf("temporary directory is on another volume: %v", relativeErr)
			}
			body := map[string]string{}
			if !tc.omit {
				body["workdir"] = tc.input
			}
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions", bytes.NewReader(encoded))
			req.Host = "127.0.0.1"
			req.Header.Set("Content-Type", "application/json")
			resp := httptest.NewRecorder()
			currentHandler := handler
			if tc.name == "configured default" {
				currentHandler = NewWithWorkDir(svc, target)
			}
			currentHandler.ServeHTTP(resp, req)
			if tc.invalid {
				var failure struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if err := json.Unmarshal(resp.Body.Bytes(), &failure); err != nil {
					t.Fatal(err)
				}
				if resp.Code != http.StatusBadRequest || failure.Error.Code != "invalid_request" {
					t.Fatalf("invalid workdir: status %d, body %s", resp.Code, resp.Body)
				}
				return
			}
			if resp.Code != http.StatusCreated {
				t.Fatalf("create: status %d, body %s", resp.Code, resp.Body)
			}
			var created struct {
				ID string `json:"session_id"`
			}
			if err := json.Unmarshal(resp.Body.Bytes(), &created); err != nil {
				t.Fatal(err)
			}
			state, err := svc.Status(t.Context(), created.ID)
			if err != nil {
				t.Fatal(err)
			}
			want, err := filepath.EvalSymlinks(tc.target)
			if err != nil {
				t.Fatal(err)
			}
			gotInfo, err := os.Stat(state.WorkDir)
			if err != nil {
				t.Fatal(err)
			}
			wantInfo, err := os.Stat(want)
			if err != nil || !os.SameFile(gotInfo, wantInfo) {
				t.Fatalf("server bound workdir %q, want %q (error: %v)", state.WorkDir, want, err)
			}
		})
	}
}
