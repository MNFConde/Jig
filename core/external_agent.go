package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"jig/session"
	"jig/workflow"
)

// OpenWithExternalAgent opts into durable action tracking for the fixed
// experimental workflow. Reopen its database with the same adapter.
func OpenWithExternalAgent(ctx context.Context, path string, agent workflow.Agent) (*Service, error) {
	if agent == nil {
		return nil, errors.New("external agent required")
	}
	s, err := open(ctx, path, agent)
	if err != nil {
		return nil, err
	}
	s.external = true
	return s, nil
}

func journalAgent(a *session.Advance, next workflow.Agent) workflow.Agent {
	counts := make(map[string]int)
	return func(ctx context.Context, in workflow.AgentInput) (string, error) {
		key := fmt.Sprintf("agent:%d:%s", in.Step, in.NodeID)
		counts[key]++
		ordinal := counts[key]
		if ordinal > 1 {
			key += fmt.Sprintf(":%d", ordinal)
		}
		data, launch, err := a.Action(ctx, key)
		if err != nil {
			return "", fmt.Errorf("%s: %w", key, err)
		}
		if !launch {
			var text string
			if err := json.Unmarshal(data, &text); err != nil {
				return "", fmt.Errorf("decode %s: %w", key, err)
			}
			return text, nil
		}
		call := ExternalCall{Session: a.Session, Key: key, Ordinal: ordinal, Step: in.Step}
		text, err := next(context.WithValue(ctx, externalKey{}, call), in)
		if err != nil || strings.TrimSpace(text) == "" {
			return "", fmt.Errorf("%w: %s has no verified response", session.ErrPending, key)
		}
		raw, err := json.Marshal(text)
		if err != nil {
			return "", fmt.Errorf("%w: encode %s", session.ErrPending, key)
		}
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err = a.SaveAction(saveCtx, key, raw); err != nil {
			return "", fmt.Errorf("%w: save %s: %v", session.ErrPending, key, err)
		}
		return text, nil
	}
}
