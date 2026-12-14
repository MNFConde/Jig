package crush

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// Available probes the resource-side restriction without opening a workspace.
func (c *Client) Available(ctx context.Context) bool {
	if c == nil || c.transport == nil {
		return false
	}
	resp, err := c.request(ctx, http.MethodGet, "/jig/text-only", nil, "")
	if err != nil {
		return false
	}
	defer closeResponse(resp)
	return resp.StatusCode == http.StatusNoContent
}

// Inspect returns only evidence of an assistant message. The pinned messages
// API has no run ID. Even one matching session cannot prove run completion.
func (c *Client) Inspect(ctx context.Context, workspace, session string) string {
	if c == nil || c.transport == nil || !validID(workspace) || !validID(session) {
		return "unavailable"
	}
	resp, err := c.request(ctx, http.MethodGet, workspacePath(workspace)+"/sessions/"+url.PathEscape(session)+"/messages", nil, "")
	if err != nil {
		return "unavailable"
	}
	if resp.StatusCode != http.StatusOK {
		closeResponse(resp)
		return "unavailable"
	}
	var messages []struct {
		ID, Role string
		Parts    json.RawMessage
	}
	if decodeResponse(resp, &messages) != nil {
		return "unavailable"
	}
	for _, m := range messages {
		if m.ID != "" && m.Role == "assistant" {
			return "unlinked_message"
		}
	}
	return "no_answer"
}
