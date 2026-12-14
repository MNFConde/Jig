package crush

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTransportFailuresNeverFallBack(t *testing.T) {
	for _, stage := range []string{"events", "agent", "init", "text-only", "cancel"} {
		for _, failure := range []string{"disconnect", "redirect", "malformed"} {
			t.Run(stage+"/"+failure, func(t *testing.T) {
				hits := 0
				tr := clientTransport(func(r *http.Request) (*http.Response, error) {
					name := filepath.Base(r.URL.Path)
					if name == stage {
						hits++
						switch failure {
						case "disconnect":
							return nil, io.ErrUnexpectedEOF
						case "redirect":
							return testResponse(302, "secret"), nil
						default:
							return testResponse(502, "secret"), nil
						}
					}
					switch name {
					case "events":
						return testResponse(200, ""), nil
					case "agent":
						if r.Method != "GET" {
							t.Fatal("unrestricted dispatch")
						}
						return testResponse(200, "{}"), nil
					case "init":
						return testResponse(200, ""), nil
					}
					t.Fatalf("unexpected fallback %s", r.URL)
					return nil, nil
				})
				c := New(tr)
				c.workspace, c.session = "w", "s"
				var err error
				if stage == "cancel" {
					err = c.Cancel(t.Context(), "w", "s")
				} else {
					_, err = c.Run(t.Context(), "w", "s", "jig-text-v1-test", "secret")
				}
				if err != ErrUnconfirmed || hits != 1 {
					t.Fatal(err, hits)
				}
			})
		}
	}
}

func TestWorkspaceFailureBeforeSubmission(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/jig/text-only", "/v1/workspaces", "/v1/workspaces/w/sessions"} {
		for _, disconnect := range []bool{true, false} {
			c := New(clientTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == path {
					if disconnect {
						return nil, io.ErrUnexpectedEOF
					}
					return testResponse(500, "secret"), nil
				}
				if r.URL.Path == "/v1/jig/text-only" {
					return testResponse(204, ""), nil
				}
				if r.URL.Path == "/v1/workspaces" {
					return jsonResponse(200, map[string]string{"id": "w", "path": dir}), nil
				}
				t.Fatal("unexpected dispatch")
				return nil, nil
			}))
			if _, _, err := c.Prepare(t.Context(), dir); err == nil {
				t.Fatal(path)
			}
			if _, _, err := c.Prepare(t.Context(), dir); err != ErrClientState {
				t.Fatal(err)
			}
		}
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", file, file + "-missing"} {
		c := New(clientTransport(func(*http.Request) (*http.Response, error) { return testResponse(204, ""), nil }))
		if _, _, err := c.Prepare(t.Context(), bad); err != ErrWorkspacePath {
			t.Fatal(err)
		}
	}
}

func TestUntrustedMessageFrames(t *testing.T) {
	for _, frame := range []string{"data: invalid\n", "data: " + `{"type":"run_complete","payload":{"payload":1}}` + "\n"} {
		_, err := verifyCompletion(t.Context(), strings.NewReader(frame), "s", "r", nil)
		if err != ErrUnconfirmed {
			t.Fatal(err)
		}
	}
	for _, body := range []string{`{`, `[{"id":"m","role":"assistant","parts":[{"type":"tool"},{"type":"text","data":1}]}]`} {
		if matchesMessage([]byte(body), completion{Message: "m", Text: "secret"}) {
			t.Fatal(body)
		}
	}
	c := New(clientTransport(func(*http.Request) (*http.Response, error) { return testResponse(200, "invalid"), nil }))
	if c.ensureAgent(t.Context(), "w") != ErrClientRequest {
		t.Fatal("bad status accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if c.Available(ctx) || c.Inspect(ctx, "w", "s") != "unavailable" {
		t.Fatal("cancel ignored")
	}
	if _, err := verifyCompletion(ctx, strings.NewReader(""), "s", "r", nil); err != ErrUnconfirmed {
		t.Fatal(err)
	}
}
