package crush

import (
	"net/http"
	"testing"
)

func TestInspectDoesNotConfirmUncorrelatedAnswers(t *testing.T) {
	for _, tt := range []struct {
		status     int
		body, want string
	}{
		{200, `[{"id":"m","role":"assistant","parts":[{"text":"secret"}]}]`, "unlinked_message"},
		{200, `[{"id":"u","role":"user"}]`, "no_answer"},
		{200, `{`, "unavailable"},
		{404, `secret`, "unavailable"},
	} {
		c := New(clientTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != "GET" || r.URL.Path != "/v1/workspaces/w/sessions/s/messages" {
				t.Fatal(r.URL)
			}
			return testResponse(tt.status, tt.body), nil
		}))
		if got := c.Inspect(t.Context(), "w", "s"); got != tt.want {
			t.Fatal(got)
		}
		if got := c.Inspect(t.Context(), "w", ".."); got != "unavailable" {
			t.Fatal(got)
		}
	}
}
