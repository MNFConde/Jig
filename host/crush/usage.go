package crush

import (
	"context"
	"net/http"
	"net/url"
)

// Usage reads the current input and output token counters from a Crush
// session. The pinned API exposes these as prompt_tokens and completion_tokens
// on GET /workspaces/{id}/sessions/{sid}; estimated values are reported as
// unknown. The caller controls the request deadline through ctx.
func (c *Client) Usage(ctx context.Context, workspace, session string) (input, output int64, ok bool) {
	if c == nil || ctx == nil || c.transport == nil || !validID(workspace) || !validID(session) {
		return 0, 0, false
	}

	path := workspacePath(workspace) + "/sessions/" + url.PathEscape(session)
	resp, err := c.request(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return 0, 0, false
	}
	if resp.StatusCode != http.StatusOK {
		closeResponse(resp)
		return 0, 0, false
	}

	var usage struct {
		ID               string `json:"id"`
		PromptTokens     *int64 `json:"prompt_tokens"`
		CompletionTokens *int64 `json:"completion_tokens"`
		EstimatedUsage   bool   `json:"estimated_usage"`
	}
	if decodeResponse(resp, &usage) != nil || usage.ID != session || usage.PromptTokens == nil || usage.CompletionTokens == nil || *usage.PromptTokens < 0 || *usage.CompletionTokens < 0 || usage.EstimatedUsage {
		return 0, 0, false
	}
	return *usage.PromptTokens, *usage.CompletionTokens, true
}
