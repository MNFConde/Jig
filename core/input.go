package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"jig/modeladapter"
	"jig/session"
	"jig/workflow"
)

const (
	InputAuto = "auto"
	InputTask = "task"
)

// Input records one classified turn. Only Advance executes workflow steps.
func (s *Service) Input(ctx context.Context, id string, revision int64, text, intent string) (session.InputResult, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 256*1024 {
		return session.InputResult{}, fmt.Errorf("%w: input text must be nonempty and at most 256 KiB", session.ErrInvalid)
	}
	if intent != "" && intent != InputAuto && intent != InputTask {
		return session.InputResult{}, fmt.Errorf("%w: intent must be auto or task", session.ErrInvalid)
	}
	return s.store.SubmitInput(ctx, id, revision, text, func(state session.Session, turns []session.InputTurn) (session.InputDecision, error) {
		if intent == InputTask {
			return session.InputDecision{Kind: "task"}, nil
		}
		return s.classifyInput(ctx, state, turns, text)
	})
}

func (s *Service) classifyInput(ctx context.Context, state session.Session, turns []session.InputTurn, text string) (session.InputDecision, error) {
	raw, err := s.store.ReadSnapshot(ctx, state.WorkflowVersion)
	if err != nil {
		return session.InputDecision{}, err
	}
	definition, err := workflow.Parse(raw)
	if err != nil {
		return session.InputDecision{}, err
	}
	if definition.Simulation == "mock-v1" {
		return mockInputResponse(state, turns, text), nil
	}
	if s.agent == nil && definition.Model == nil {
		return session.InputDecision{Kind: "clarification", Text: "离线演示需要明确任务。请用 /task 加上任务说明。"}, nil
	}
	// Limit historical context independently of the current input size.
	historyBytes := 0
	first := len(turns)
	for first > 0 && historyBytes+len(turns[first-1].Text) <= 64*1024 {
		first--
		historyBytes += len(turns[first].Text)
	}
	payload, _ := json.Marshal(struct {
		History []session.InputTurn    `json:"history"`
		Pending *session.Clarification `json:"pending,omitempty"`
		Input   string                 `json:"input"`
	}{turns[first:], state.Clarification, text})
	var response string
	if s.agent != nil {
		response, err = s.agent(ctx, workflow.AgentInput{Kind: "input", NodeID: "input", Messages: []string{string(payload)}})
	} else {
		response, err = modeladapter.RespondToInput(ctx, *definition.Model, string(payload))
	}
	if err != nil {
		if ctx.Err() != nil {
			return session.InputDecision{}, ctx.Err()
		}
		return session.InputDecision{}, fmt.Errorf("%w: %s", ErrExecutionFailed, session.ModelDiagnostic("model_request_failed", modeladapter.FailureReason(err)))
	}
	var decision struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
	}
	decoder := json.NewDecoder(strings.NewReader(response))
	decoder.DisallowUnknownFields()
	if json.Valid([]byte(response)) && decoder.Decode(&decision) == nil && strings.TrimSpace(decision.Text) != "" && len(decision.Text) <= 256*1024 {
		switch decision.Kind {
		case "conversation", "clarification", "task":
			return session.InputDecision{Kind: decision.Kind, Text: strings.TrimSpace(decision.Text)}, nil
		}
	}
	return session.InputDecision{Kind: "clarification", Text: "请补充你想完成的具体事项，或说明你想了解什么。"}, nil
}
