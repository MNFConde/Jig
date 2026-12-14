package crush

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// VerifyText checks an already subscribed v1 event stream against the same
// workspace's durable messages. transport must dial the authenticated local
// socket. The caller owns the stream and its cancellation.
func VerifyText(ctx context.Context, transport http.RoundTripper, stream io.Reader, workspaceID, sessionID, runID string) (string, error) {
	if transport == nil || stream == nil || !validID(workspaceID) || !validID(sessionID) {
		return "", ErrUnconfirmed
	}
	endpoint := "http://localhost/v1/workspaces/" + url.PathEscape(workspaceID) + "/sessions/" + url.PathEscape(sessionID) + "/messages"
	return verifyCompletion(ctx, stream, sessionID, runID, func(ctx context.Context) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, ErrUnconfirmed
		}
		// RoundTrip never follows redirects.
		resp, err := transport.RoundTrip(req)
		if err != nil {
			return nil, ErrUnconfirmed
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, ErrUnconfirmed
		}
		const limit = 16 << 20
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || len(data) > limit {
			return nil, ErrUnconfirmed
		}
		return data, nil
	})
}

func validID(id string) bool {
	return strings.TrimSpace(id) != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\%")
}
