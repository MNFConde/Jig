package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"jig/workflow"
)

type client struct {
	http          *http.Client
	base, id, sid string
}

func (c *client) request(ctx context.Context, path string, data any, status int) (io.ReadCloser, error) {
	method := "GET"
	var body io.Reader
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		method = "POST"
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost/v1"+c.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != status {
		res.Body.Close()
		return nil, fmt.Errorf("%s: HTTP %d", path, res.StatusCode)
	}
	return res.Body, nil
}
func (c *client) call(ctx context.Context, path string, data, out any) error {
	body, err := c.request(ctx, path, data, 200)
	if err != nil {
		return err
	}
	defer body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(body).Decode(out)
}
func connect(ctx context.Context, dir string) (*client, error) {
	sock := os.Getenv("CRUSH_SOCKET")
	if !filepath.IsAbs(sock) {
		return nil, fmt.Errorf("expected isolated unix socket")
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}
	c := &client{http: &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, id: uuid.NewString()}
	var ws, session struct{ ID string }
	if err := c.call(ctx, "/workspaces", map[string]string{"path": dir, "client_id": c.id}, &ws); err != nil {
		return nil, err
	}
	if ws.ID == "" {
		return nil, fmt.Errorf("missing workspace")
	}
	c.base = "/workspaces/" + ws.ID
	if err := c.call(ctx, "/sessions", map[string]string{"title": "Jig fixture"}, &session); err != nil {
		return nil, err
	}
	if session.ID == "" {
		return nil, fmt.Errorf("missing session")
	}
	c.sid = session.ID
	return c, nil
}

type completion struct {
	Session     string `json:"session_id"`
	Run         string `json:"run_id"`
	Message     string `json:"message_id"`
	Text, Error string
	Cancelled   bool
}

func (c *client) run(ctx context.Context, in workflow.AgentInput, rid string) (completion, error) {
	var zero completion
	events, err := c.request(ctx, "/events?client_id="+c.id, nil, 200)
	if err != nil {
		return zero, err
	}
	defer events.Close()
	if err = c.call(ctx, "/current-session?client_id="+c.id, map[string]string{"session_id": c.sid}, nil); err != nil {
		return zero, err
	}
	if err = c.call(ctx, "/agent/init", map[string]bool{"interactive": true}, nil); err != nil {
		return zero, err
	}
	contextData, err := json.Marshal([]any{in.Plan, in.Messages, in.TestResult})
	if err != nil {
		return zero, err
	}
	prompt := fmt.Sprintf("NODE=%s\nSTEP=%d\n%s\n%s\n%s", in.NodeID, in.Step, in.StepTitle, in.Prompt, contextData)
	body, err := c.request(ctx, "/agent", map[string]string{"session_id": c.sid, "run_id": rid, "prompt": prompt}, 202)
	if err != nil {
		return zero, err
	}
	body.Close()
	scan := bufio.NewScanner(events)
	scan.Buffer(nil, 4<<20)
	for scan.Scan() {
		line, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		var ev struct {
			Type    string
			Payload struct{ Payload json.RawMessage }
		}
		if err = json.Unmarshal([]byte(line), &ev); err != nil {
			return zero, err
		}
		data := ev.Payload.Payload
		switch ev.Type {
		case "permission_request":
			if err = c.fixturePermission(ctx, in, data); err != nil {
				return zero, err
			}
		case "run_complete":
			var done completion
			if err = json.Unmarshal(data, &done); err != nil {
				return zero, err
			}
			if done.Run != rid || done.Session != c.sid {
				continue
			}
			if done.Cancelled {
				fmt.Println("matched cancelled run")
			}
			if done.Cancelled || done.Error != "" || done.Message == "" || strings.TrimSpace(done.Text) == "" {
				return zero, fmt.Errorf("unconfirmed completion at %s", in.NodeID)
			}
			return done, c.verify(ctx, done)
		}
	}
	if scan.Err() != nil {
		return zero, scan.Err()
	}
	return zero, io.ErrUnexpectedEOF
}

func (c *client) verify(ctx context.Context, done completion) error {
	for i := 0; i < 10; i++ {
		var messages []struct {
			ID, Role string
			Parts    []struct {
				Type string
				Data json.RawMessage
			}
		}
		if err := c.call(ctx, "/sessions/"+c.sid+"/messages", nil, &messages); err != nil {
			return err
		}
		for _, m := range messages {
			if m.ID != done.Message || m.Role != "assistant" {
				continue
			}
			for _, part := range m.Parts {
				var text struct{ Text string }
				if part.Type == "text" && json.Unmarshal(part.Data, &text) == nil && text.Text == done.Text {
					return nil
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("no matching persisted assistant message")
}
