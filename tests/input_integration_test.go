package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jig/core"
	"jig/session"
	"jig/tui"
	"jig/web"
	"jig/workflow"
)

func TestInputAndClarificationLocalHTTPParity(t *testing.T) {
	for _, mode := range []string{"local", "http"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			db := filepath.Join(t.TempDir(), "state.db")
			var workflowCalls atomic.Int32
			agent := func(ctx context.Context, input workflow.AgentInput) (string, error) {
				if input.Kind == "input" {
					var req struct {
						Input   string                 `json:"input"`
						Pending *session.Clarification `json:"pending"`
					}
					if err := json.Unmarshal([]byte(input.Messages[0]), &req); err != nil {
						return "", err
					}
					switch req.Input {
					case "hello":
						return `{"kind":"conversation","text":"Hello!"}`, nil
					case "please do it":
						return `{"kind":"clarification","text":"Which file?"}`, nil
					case "unstructured":
						return "I cannot classify this.", nil
					case "provider unavailable":
						return "", errors.New("provider failure with private detail")
					case "check notes.txt":
						if req.Pending == nil || req.Pending.Text == "" {
							return "", errors.New("missing input clarification context")
						}
						return `{"kind":"task","text":"Check notes.txt for errors"}`, nil
					}
				}
				workflowCalls.Add(1)
				history := strings.Join(input.Messages, "\n")
				if input.Kind == workflow.KindPlan {
					if !strings.Contains(history, "Check notes.txt for errors") || strings.Contains(history, "Hello!") || strings.Contains(history, "please do it") {
						t.Errorf("workflow got unexpected context: %s", history)
					}
					if !strings.Contains(history, "Use UTF-8") {
						return `{"jig_clarification":"Which encoding?"}`, nil
					}
				}
				return workflow.FixedAgent(ctx, input)
			}
			svc, err := core.OpenWithAgent(ctx, db, agent)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			type inputBackend interface {
				tui.Backend
				tui.InputBackend
			}
			var backend inputBackend = tui.LocalBackend{Service: svc}
			if mode == "http" {
				server := httptest.NewServer(web.New(svc))
				defer server.Close()
				backend, err = tui.NewHTTPBackend(server.URL)
				if err != nil {
					t.Fatal(err)
				}
			}
			state, err := backend.Create(ctx, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			send := func(text, wantKind string) session.InputResult {
				t.Helper()
				result, err := backend.Input(ctx, state.ID, state.Revision, text, "auto")
				if err != nil || result.Kind != wantKind || result.Session.Revision != state.Revision+1 {
					t.Fatalf("input %q: %+v / %v", text, result, err)
				}
				state = result.Session
				return result
			}
			assertBlocked := func() {
				t.Helper()
				for _, err := range []error{
					func() error { _, err := backend.Advance(ctx, state.ID, state.Revision); return err }(),
					func() error { _, err := backend.Append(ctx, state.ID, state.Revision, "legacy"); return err }(),
				} {
					if err == nil || !strings.Contains(err.Error(), "clarification_required") {
						t.Fatalf("mutation bypassed clarification: %v", err)
					}
				}
			}
			send("hello", "conversation")
			if _, err := backend.Input(ctx, state.ID, state.Revision, "provider unavailable", "auto"); err == nil || strings.Contains(err.Error(), "private detail") {
				t.Fatalf("unexpected input failure: %v", err)
			}
			current, err := backend.Status(ctx, state.ID)
			if err != nil || current.Revision != state.Revision || current.Clarification != nil {
				t.Fatalf("unsuccessful input changed session: %+v / %v", current, err)
			}
			waiting := send("please do it", "clarification")
			if waiting.Session.Clarification == nil || waiting.Session.Clarification.Text != "Which file?" {
				t.Fatalf("waiting: %+v", waiting)
			}
			assertBlocked()
			lookup, err := core.Open(ctx, db)
			if err != nil {
				t.Fatal(err)
			}
			reopened, err := lookup.Status(ctx, state.ID)
			lookup.Close()
			if err != nil || reopened.Clarification == nil || *reopened.Clarification != *state.Clarification {
				t.Fatalf("reopened clarification = %+v / %v", reopened, err)
			}

			send("unstructured", "clarification")
			task := send("check notes.txt", "task")
			if task.Session.Clarification != nil || !slices.Contains(task.Recovery, "run") || workflowCalls.Load() != 0 {
				t.Fatalf("classification advanced workflow: %+v, calls %d", task, workflowCalls.Load())
			}
			wait, err := backend.Advance(ctx, state.ID, state.Revision)
			if err != nil || wait.Clarification == nil || wait.Clarification.Scope != "workflow" || wait.CheckpointID != state.CheckpointID || workflowCalls.Load() != 1 {
				t.Fatalf("workflow did not wait at the base checkpoint: %+v / %v", wait, err)
			}
			state = wait
			assertBlocked()
			replied := send("Use UTF-8", "task")
			if replied.Session.Clarification != nil || !slices.Equal(replied.Recovery, []string{"continue"}) || workflowCalls.Load() != 1 {
				t.Fatalf("reply advanced workflow: %+v, calls %d", replied, workflowCalls.Load())
			}
			done, err := backend.Advance(ctx, state.ID, state.Revision)
			if err != nil || done.Status != "completed" {
				t.Fatalf("continue: %+v / %v", done, err)
			}
			_, events, _, err := backend.ReadEventBatch(ctx, state.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			var linked, answered bool
			for _, event := range events {
				if event.Type == "conversation_reply" && strings.Contains(string(event.Data), "Hello!") {
					answered = true
				}
				if event.Type == "input_message" && strings.Contains(string(event.Data), "Use UTF-8") && strings.Contains(string(event.Data), "reply_to") {
					linked = true
				}
			}
			if !linked || !answered {
				t.Fatalf("missing durable answer or reply link: %+v", events)
			}
		})
	}
}

func TestInputRevisionFencesAppendAndAdvance(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	svc, err := core.OpenWithAgent(ctx, filepath.Join(t.TempDir(), "state.db"), func(ctx context.Context, input workflow.AgentInput) (string, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-release:
			return `{"kind":"conversation","text":"Hi"}`, nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	current, err := svc.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	completed := make(chan error, 1)
	go func() {
		_, err := svc.Input(ctx, current.ID, current.Revision, "hello", "auto")
		completed <- err
	}()
	defer func() {
		close(release)
		if err := <-completed; err != nil {
			t.Errorf("original input: %v", err)
		}
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("input did not reach classifier")
	}
	_, inputErr := svc.Input(ctx, current.ID, current.Revision, "another", "task")
	_, appendErr := svc.Append(ctx, current.ID, current.Revision, "legacy")
	_, advanceErr := svc.Advance(ctx, current.ID, current.Revision)
	if !errors.Is(inputErr, session.ErrConflict) || !errors.Is(appendErr, session.ErrConflict) || !errors.Is(advanceErr, session.ErrConflict) {
		t.Fatalf("competing input, append or advance received %v, %v, %v", inputErr, appendErr, advanceErr)
	}
	if calls.Load() != 1 {
		t.Fatalf("callback called %d times", calls.Load())
	}
}
