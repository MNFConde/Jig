// Package jig implements the workflow and session operations shared by Jig's interfaces.
package jig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"jig/modeladapter"
	"jig/session"
	"jig/workflow"
)

type Service struct {
	store *session.Store
	agent workflow.Agent
}

var ErrInvalidPlan = errors.New("invalid_plan")

func Open(ctx context.Context, path string) (*Service, error) {
	return open(ctx, path, nil)
}

// OpenWithAgent opens the core service with an injected Agent implementation.
func OpenWithAgent(ctx context.Context, path string, agent workflow.Agent) (*Service, error) {
	if agent == nil {
		agent = workflow.FixedAgent
	}
	return open(ctx, path, agent)
}

func open(ctx context.Context, path string, agent workflow.Agent) (*Service, error) {
	store, err := session.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	return &Service{store: store, agent: agent}, nil
}

func (s *Service) Close() error { return s.store.Close() }

type Publication struct {
	Version string `json:"workflow_version"`
	Status  string `json:"status"`
}

// ValidateWorkflow parses and compiles the definition without opening storage.
func ValidateWorkflow(ctx context.Context, input []byte) (Publication, error) {
	result, _, err := buildSnapshot(ctx, input)
	return result, err
}

func (s *Service) PublishWorkflow(ctx context.Context, input []byte) (Publication, error) {
	result, snapshot, err := buildSnapshot(ctx, input)
	if err != nil {
		return Publication{}, err
	}
	if err := s.store.Publish(ctx, result.Version, snapshot); err != nil {
		return Publication{}, err
	}
	result.Status = "published"
	return result, nil
}

func buildSnapshot(ctx context.Context, input []byte) (Publication, []byte, error) {
	definition, err := workflow.Parse(input)
	if err != nil {
		return Publication{}, nil, fmt.Errorf("%w: %w", session.ErrInvalid, err)
	}
	if _, err := workflow.Compile(ctx, definition); err != nil {
		return Publication{}, nil, fmt.Errorf("%w: compile workflow: %w", session.ErrInvalid, err)
	}
	snapshot, err := json.Marshal(definition)
	if err != nil {
		return Publication{}, nil, fmt.Errorf("encode workflow snapshot: %w", err)
	}
	return Publication{Version: definition.Version, Status: "validated"}, snapshot, nil
}

func (s *Service) Create(ctx context.Context, workDir string) (session.Session, error) {
	path, err := filepath.Abs(workDir)
	if err != nil {
		return session.Session{}, fmt.Errorf("%w: work directory: %w", session.ErrInvalid, err)
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return session.Session{}, fmt.Errorf("%w: work directory: %w", session.ErrInvalid, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return session.Session{}, fmt.Errorf("%w: work directory: %w", session.ErrInvalid, err)
	}
	if !info.IsDir() {
		return session.Session{}, fmt.Errorf("%w: work directory %q is not a directory", session.ErrInvalid, path)
	}
	return s.store.Create(ctx, path)
}

func (s *Service) Append(ctx context.Context, id string, expected int64, text string) (session.Session, error) {
	if strings.TrimSpace(text) == "" {
		return session.Session{}, fmt.Errorf("%w: message must not be empty", session.ErrInvalid)
	}
	return s.store.Append(ctx, id, expected, text)
}

func (s *Service) Status(ctx context.Context, id string) (session.Session, error) {
	return s.store.Status(ctx, id)
}

func (s *Service) ReadEvents(ctx context.Context, id string, after int64) (session.Session, []session.Event, error) {
	if after < 0 {
		return session.Session{}, nil, fmt.Errorf("%w: event cursor must be nonnegative", session.ErrInvalid)
	}
	// Read the status after events so its committed revision is at least as new as
	// the event list, even when a different process advances during the query.
	events, err := s.store.Events(ctx, id, after)
	if err != nil {
		return session.Session{}, nil, err
	}
	state, err := s.store.Status(ctx, id)
	return state, events, err
}

// Advance runs until the next complete plan step or a terminal condition.
func (s *Service) Advance(ctx context.Context, id string, expected int64) (state session.Session, retErr error) {
	attempt, err := s.store.Claim(ctx, id, expected)
	if err != nil {
		if errors.Is(err, session.ErrPending) || errors.Is(err, session.ErrConflict) {
			state, _ = s.store.Status(ctx, id)
		}
		return state, err
	}
	defer func() {
		if err := attempt.Close(); err != nil {
			retErr = errors.Join(retErr, err)
		}
	}()
	state = attempt.Session
	snapshot, err := s.store.ReadSnapshot(ctx, state.WorkflowVersion)
	if err != nil {
		return state, fmt.Errorf("load pinned workflow: %w", err)
	}
	definition, err := workflow.Parse(snapshot)
	if err != nil {
		return state, fmt.Errorf("read pinned workflow: %w", err)
	}
	agent := s.agent
	if agent == nil {
		agent, err = modeladapter.ForDefinition(ctx, definition.Model, state.WorkDir)
		if err != nil {
			return state, fmt.Errorf("configure pinned model adapter: %w", err)
		}
	}
	graph, err := workflow.Compile(ctx, definition)
	if err != nil {
		return state, fmt.Errorf("compile pinned workflow: %w", err)
	}
	acceptedPlan := make([]workflow.PlanStep, len(attempt.Plan))
	for i, step := range attempt.Plan {
		acceptedPlan[i] = workflow.PlanStep{ID: step.ID, Title: step.Title}
	}
	result, runErr := graph.RunWithPlan(ctx, attempt.Checkpoint, attempt.Messages, agent,
		func(ctx context.Context, node workflow.Node, step int) (workflow.CommandResult, error) {
			return runAction(ctx, attempt, node, step)
		}, acceptedPlan, attempt.PlanResponse, attempt.PlanContext,
		func(ctx context.Context, plan []workflow.PlanStep, response, planContext string) error {
			stored := make([]session.PlanStep, len(plan))
			for i, item := range plan {
				stored[i] = session.PlanStep{ID: item.ID, Title: item.Title}
			}
			return attempt.SavePlan(ctx, stored, response, planContext)
		})
	if runErr != nil {
		if errors.Is(runErr, workflow.ErrInvalidPlan) {
			events := make([]session.Event, 0, len(result.Events)+1)
			for _, event := range result.Events {
				events = append(events, session.Event{Type: event.Type, NodeID: event.NodeID, Step: event.Step, Data: event.Data})
			}
			events = append(events, session.Event{Type: "failed"})
			committed, err := attempt.Commit(ctx, "failed", attempt.Checkpoint, events)
			if err != nil {
				return state, err
			}
			var detail struct {
				Message string `json:"message"`
			}
			for _, event := range result.Events {
				if event.Type == "invalid_plan" {
					_ = json.Unmarshal(event.Data, &detail)
					break
				}
			}
			committed.Diagnostic = detail.Message
			return committed, fmt.Errorf("%w: %s", ErrInvalidPlan, detail.Message)
		}
		if !errors.Is(runErr, session.ErrPending) {
			return state, runErr
		}
		result.Status = "pending_confirmation"
	}
	events := make([]session.Event, 0, len(result.Events)+1)
	for _, event := range result.Events {
		events = append(events, session.Event{
			Type: event.Type, NodeID: event.NodeID, Step: event.Step, Data: event.Data,
		})
	}
	events = append(events, session.Event{Type: result.Status})
	committed, err := attempt.Commit(ctx, result.Status, result.Checkpoint, events)
	if err != nil {
		if committed.ID != "" {
			return committed, err
		}
		return state, err
	}
	if committed.Status == "failed" {
		return committed, errors.New("configured command failed and stopped the workflow")
	}
	return committed, runErr
}
