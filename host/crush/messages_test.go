package crush

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type messageTransport func(*http.Request) (*http.Response, error)

func (f messageTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestVerifyTextReadOnly(t *testing.T) {
	const event = "data: " + `{"type":"run_complete","payload":{"payload":{"session_id":"s","run_id":"r","message_id":"m","text":"ok"}}}` + "\n\n"
	const messages = `[{"id":"m","role":"assistant","parts":[{"type":"text","data":{"text":"o"}},{"type":"text","data":{"text":"k"}}]}]`
	for _, status := range []int{200, 302, 401, 500, 0} {
		calls := 0
		tr := messageTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != "GET" || r.URL.String() != "http://localhost/v1/workspaces/w/sessions/s/messages" {
				t.Fatal(r.Method, r.URL)
			}
			if status == 0 {
				return nil, errors.New("secret")
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(messages))}, nil
		})
		got, err := VerifyText(t.Context(), tr, strings.NewReader(event), "w", "s", "r")
		if calls != 1 || (status == 200 && (err != nil || got != "ok")) || (status != 200 && (err != ErrUnconfirmed || got != "")) {
			t.Fatal(status, calls, got, err)
		}
	}
}

func TestRejectInvalidBinding(t *testing.T) {
	tr := messageTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected request"); return nil, nil })
	for _, id := range []string{"", "..", "a/b", "%2F", "."} {
		if _, err := VerifyText(context.Background(), tr, strings.NewReader(""), id, "s", "r"); err != ErrUnconfirmed {
			t.Fatal(id, err)
		}
	}
}
