package crush

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

const privateCompletionText = "completion-secret-must-not-escape"

func TestVerifyCompletionAcceptsMatchingPersistedMessage(t *testing.T) {
	stream := strings.NewReader(messageFrame() + runCompleteFrame("session-1", "run-1", "message-1", "verified answer", "", false))
	fetch := func(context.Context) ([]byte, error) {
		return persistedMessages(t, persistedMessage("message-1", "assistant", "verified answer")), nil
	}

	got, err := verifyCompletion(context.Background(), stream, "session-1", "run-1", fetch)
	if err != nil {
		t.Fatalf("verifyCompletion() error = %v", err)
	}
	if got != "verified answer" {
		t.Fatalf("verifyCompletion() = %q, want %q", got, "verified answer")
	}
}

func TestVerifyCompletionRejectsUnrelatedCompletions(t *testing.T) {
	tests := []struct {
		name      string
		sessionID string
		runID     string
	}{
		{name: "other session", sessionID: "session-2", runID: "run-1"},
		{name: "other run", sessionID: "session-1", runID: "run-2"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stream := strings.NewReader(runCompleteFrame(test.sessionID, test.runID, "message-1", privateCompletionText, "", false))
			_, err := verifyCompletion(context.Background(), stream, "session-1", "run-1", func(context.Context) ([]byte, error) {
				return persistedMessages(t, persistedMessage("message-1", "assistant", privateCompletionText)), nil
			})
			assertUnconfirmed(t, err, privateCompletionText)
		})
	}
}

func TestVerifyCompletionRejectsCancelledRun(t *testing.T) {
	stream := strings.NewReader(runCompleteFrame("session-1", "run-1", "message-1", privateCompletionText, "", true))
	_, err := verifyCompletion(context.Background(), stream, "session-1", "run-1", func(context.Context) ([]byte, error) {
		return persistedMessages(t, persistedMessage("message-1", "assistant", privateCompletionText)), nil
	})
	assertUnconfirmed(t, err, privateCompletionText)
}

func TestVerifyCompletionRejectsEmptyAnswer(t *testing.T) {
	stream := strings.NewReader(runCompleteFrame("session-1", "run-1", "message-1", " \n\t", "", false))
	_, err := verifyCompletion(context.Background(), stream, "session-1", "run-1", func(context.Context) ([]byte, error) {
		return persistedMessages(t, persistedMessage("message-1", "assistant", " \n\t")), nil
	})
	assertUnconfirmed(t, err, " \n\t")
}

func TestVerifyCompletionRejectsRunErrorWithoutLeakingMessage(t *testing.T) {
	stream := strings.NewReader(runCompleteFrame("session-1", "run-1", "message-1", privateCompletionText, "provider failed: "+privateCompletionText, false))
	_, err := verifyCompletion(context.Background(), stream, "session-1", "run-1", func(context.Context) ([]byte, error) {
		return persistedMessages(t, persistedMessage("message-1", "assistant", privateCompletionText)), nil
	})
	assertUnconfirmed(t, err, privateCompletionText)
}

func TestVerifyCompletionTreatsStreamDisconnectAsUnconfirmed(t *testing.T) {
	_, err := verifyCompletion(context.Background(), strings.NewReader(messageFrame()), "session-1", "run-1", func(context.Context) ([]byte, error) {
		t.Fatal("fetch called without a matching completion")
		return nil, nil
	})
	assertUnconfirmed(t, err, "verified answer")
}

func TestVerifyCompletionTreatsReadAndFetchErrorsAsUnconfirmed(t *testing.T) {
	t.Run("stream read error", func(t *testing.T) {
		_, err := verifyCompletion(context.Background(), errorReader{err: errors.New(privateCompletionText)}, "session-1", "run-1", func(context.Context) ([]byte, error) {
			t.Fatal("fetch called after stream read error")
			return nil, nil
		})
		assertUnconfirmed(t, err, privateCompletionText)
	})

	t.Run("fetch error", func(t *testing.T) {
		stream := strings.NewReader(runCompleteFrame("session-1", "run-1", "message-1", "verified answer", "", false))
		_, err := verifyCompletion(context.Background(), stream, "session-1", "run-1", func(context.Context) ([]byte, error) {
			return nil, errors.New(privateCompletionText)
		})
		assertUnconfirmed(t, err, privateCompletionText)
	})
}

func TestVerifyCompletionWaitsForPersistedMessage(t *testing.T) {
	stream := strings.NewReader(runCompleteFrame("session-1", "run-1", "message-1", "verified answer", "", false))
	attempts := 0
	fetch := func(context.Context) ([]byte, error) {
		attempts++
		if attempts == 1 {
			return []byte(`[]`), nil
		}
		return persistedMessages(t, persistedMessage("message-1", "assistant", "verified answer")), nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := verifyCompletion(ctx, stream, "session-1", "run-1", fetch)
	if err != nil {
		t.Fatalf("verifyCompletion() error = %v", err)
	}
	if got != "verified answer" {
		t.Fatalf("verifyCompletion() = %q, want %q", got, "verified answer")
	}
	if attempts < 2 {
		t.Fatalf("fetch attempts = %d, want at least 2", attempts)
	}
}

func TestVerifyCompletionRejectsMismatchedPersistedMessage(t *testing.T) {
	tests := []struct {
		name    string
		message testMessage
	}{
		{name: "wrong message ID", message: persistedMessage("other-message", "assistant", "verified answer")},
		{name: "wrong role", message: persistedMessage("message-1", "user", "verified answer")},
		{name: "different text", message: persistedMessage("message-1", "assistant", "different answer")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stream := strings.NewReader(runCompleteFrame("session-1", "run-1", "message-1", "verified answer", "", false))
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			_, err := verifyCompletion(ctx, stream, "session-1", "run-1", func(context.Context) ([]byte, error) {
				return persistedMessages(t, test.message), nil
			})
			assertUnconfirmed(t, err, "different answer")
		})
	}
}

func assertUnconfirmed(t *testing.T, err error, forbidden ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("verifyCompletion() error = nil, want an unconfirmed result")
	}
	if !errors.Is(err, ErrUnconfirmed) {
		t.Fatalf("verifyCompletion() error = %v, want errors.Is(err, ErrUnconfirmed)", err)
	}
	for _, text := range forbidden {
		if text != "" && strings.Contains(err.Error(), text) {
			t.Fatalf("verifyCompletion() error leaked %q: %v", text, err)
		}
	}
}

func messageFrame() string {
	return "data: {\"type\":\"message\",\"payload\":{\"type\":\"updated\",\"payload\":{}}}\n\n"
}

func runCompleteFrame(sessionID, runID, messageID, text, runError string, cancelled bool) string {
	completion, _ := json.Marshal(map[string]any{
		"session_id": sessionID,
		"run_id":     runID,
		"message_id": messageID,
		"text":       text,
		"error":      runError,
		"cancelled":  cancelled,
	})
	event, _ := json.Marshal(map[string]any{
		"type": "run_complete",
		"payload": map[string]any{
			"type":    "created",
			"payload": json.RawMessage(completion),
		},
	})
	return "data: " + string(event) + "\n\n"
}

type testMessage struct {
	ID    string     `json:"id"`
	Role  string     `json:"role"`
	Parts []testPart `json:"parts"`
}

type testPart struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

func persistedMessage(id, role, text string) testMessage {
	data, _ := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: text})
	return testMessage{
		ID:   id,
		Role: role,
		Parts: []testPart{{
			Type: "text",
			Data: data,
		}},
	}
}

func persistedMessages(t *testing.T, messages ...testMessage) []byte {
	t.Helper()
	data, err := json.Marshal(messages)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

type errorReader struct {
	err error
}

func (r errorReader) Read([]byte) (int, error) {
	return 0, r.err
}

var _ io.Reader = errorReader{}
