package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jig/tui"
)

func TestRemoteTUIForwardsWorkdirToServer(t *testing.T) {
	for _, tc := range []struct {
		name, flag, want string
		setFlag          bool
		bad              bool
	}{
		{name: "default uses server directory", want: ""},
		{name: "relative path", flag: "../server-work", want: "../server-work", setFlag: true},
		{name: "foreign absolute path", flag: `C:\server\work`, want: `C:\server\work`, setFlag: true},
		{name: "invalid path from server", flag: "missing", want: "missing", setFlag: true, bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/sessions" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				var body struct {
					WorkDir string `json:"workdir"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				got <- body.WorkDir
				if tc.bad {
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"error":{"code":"invalid_request","message":"invalid work directory"}}`)
					return
				}
				fmt.Fprint(w, `{"session_id":"created","status":"ready"}`)
			}))
			defer server.Close()
			command := tuiCommand(nil, nil, func(ctx context.Context, backend tui.Backend, dir, _ string, _ tui.RunOptions) error {
				_, err := backend.Create(ctx, dir)
				return err
			})
			args := []string{"--server", server.URL}
			if tc.setFlag {
				args = append(args, "--workdir", tc.flag)
			}
			command.SetArgs(args)
			err := command.ExecuteContext(t.Context())
			if tc.bad && (err == nil || !strings.Contains(err.Error(), "invalid_request")) {
				t.Fatalf("invalid path error = %v", err)
			}
			if !tc.bad && err != nil {
				t.Fatal(err)
			}
			select {
			case dir := <-got:
				if dir != tc.want {
					t.Fatalf("server received workdir %q, want %q", dir, tc.want)
				}
			default:
				t.Fatal("server received no request")
			}
		})
	}
}

func TestRemoteTUIEditorURLNeverStartsClientLocalEditor(t *testing.T) {
	var captured tui.RunOptions
	command := tuiCommand(nil, nil, func(_ context.Context, _ tui.Backend, _, _ string, options tui.RunOptions) error {
		captured = options
		return nil
	})
	command.SetArgs([]string{"--server", "http://127.0.0.1:8080", "--editor-url", "https://editor.example"})
	if err := command.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if captured.EditorURL != "https://editor.example" || captured.StartEditor != nil || captured.OpenBrowser == nil {
		t.Fatalf("remote TUI editor options = %+v; remote mode must not start a local editor process", captured)
	}
}
