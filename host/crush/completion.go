// Package crush translates Crush v1 responses for the workflow host.
package crush

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

// ErrUnconfirmed deliberately omits prompts, remote errors and message bodies.
var ErrUnconfirmed = errors.New("crush: unconfirmed result")

type completion struct {
	Session     string `json:"session_id"`
	Run         string `json:"run_id"`
	Message     string `json:"message_id"`
	Text, Error string
	Cancelled   bool
}

// The caller owns the stream and must bind it to ctx. This verifies text only.
// Tool effects require separate evidence before committing a workflow action.
func verifyCompletion(ctx context.Context, stream io.Reader, sessionID, runID string, fetch func(context.Context) ([]byte, error)) (string, error) {
	if sessionID == "" || runID == "" || ctx.Err() != nil {
		return "", ErrUnconfirmed
	}
	scan := bufio.NewScanner(stream)
	scan.Buffer(nil, 4<<20)
	for scan.Scan() {
		// The pinned server emits one JSON data line per event.
		data, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		var event struct {
			Type    string
			Payload struct{ Payload json.RawMessage }
		}
		if json.Unmarshal([]byte(data), &event) != nil {
			return "", ErrUnconfirmed
		}
		if event.Type != "run_complete" {
			continue
		}
		var done completion
		if json.Unmarshal(event.Payload.Payload, &done) != nil {
			return "", ErrUnconfirmed
		}
		if done.Session != sessionID || done.Run != runID {
			continue
		}
		if done.Cancelled || done.Error != "" || strings.TrimSpace(done.Message) == "" || strings.TrimSpace(done.Text) == "" {
			return "", ErrUnconfirmed
		}
		return checkStored(ctx, done, fetch)
	}
	return "", ErrUnconfirmed
}

func checkStored(ctx context.Context, done completion, fetch func(context.Context) ([]byte, error)) (string, error) {
	for attempt := range 10 {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ErrUnconfirmed
			case <-time.After(50 * time.Millisecond):
			}
		}
		data, err := fetch(ctx)
		if err != nil || ctx.Err() != nil {
			return "", ErrUnconfirmed
		}
		if matchesMessage(data, done) {
			return done.Text, nil
		}
	}
	return "", ErrUnconfirmed
}

func matchesMessage(data []byte, done completion) bool {
	var messages []struct {
		ID, Role string
		Parts    []struct {
			Type string
			Data json.RawMessage
		}
	}
	if json.Unmarshal(data, &messages) != nil {
		return false
	}
	for _, msg := range messages {
		if msg.ID != done.Message || msg.Role != "assistant" {
			continue
		}
		var text strings.Builder
		for _, part := range msg.Parts {
			if part.Type != "text" {
				continue
			}
			var body struct{ Text string }
			if json.Unmarshal(part.Data, &body) != nil {
				return false
			}
			text.WriteString(body.Text)
		}
		return text.String() == done.Text
	}
	return false
}
