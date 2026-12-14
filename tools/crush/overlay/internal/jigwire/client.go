// Package jigwire is the private HTTP client used by the Crush Jig overlay.
package jigwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const maxResponseBytes = 1 << 20

// Client is bound to one local workflow host and workspace.
type Client struct {
	WorkspaceID string
	WorkflowID  string
	httpClient  *http.Client
	bearer      string
}

// Do sends one authenticated JSON request to a /v1 endpoint. Redirects and
// transport retries are disabled so an uncertain write is never replayed.
func (c *Client) Do(method, path string, body, out any) error {
	if c == nil || c.httpClient == nil {
		return errors.New("host client is unavailable")
	}
	if !validPath(path) {
		return errors.New("host request path is invalid")
	}
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			return errors.New("host request body is invalid")
		}
	}
	req, err := http.NewRequest(method, "http://jig.local"+path, bytes.NewReader(encoded))
	if err != nil {
		return errors.New("host request is invalid")
	}
	req.Header.Set("Authorization", "Bearer "+c.bearer)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return errors.New("host request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("host request failed (HTTP %d)", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("host response could not be read (HTTP %d)", resp.StatusCode)
	}
	if len(data) > maxResponseBytes {
		return fmt.Errorf("host response is too large (HTTP %d)", resp.StatusCode)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("host response is invalid (HTTP %d)", resp.StatusCode)
	}
	return nil
}

func validPath(path string) bool {
	if path == "" || strings.Contains(path, "#") {
		return false
	}
	u, err := url.ParseRequestURI(path)
	if err != nil || u.IsAbs() || u.Host != "" || u.Opaque != "" || u.Fragment != "" {
		return false
	}
	return u.Path == "/v1" || strings.HasPrefix(u.Path, "/v1/")
}
