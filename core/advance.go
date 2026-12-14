package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"jig/modeladapter"
	"jig/session"
	"jig/workflow"
)

// Advance runs until the next complete plan step or a terminal condition.
func (s *Service) Advance(ctx context.Context, id string, expected int64) (state session.Session, retErr error) {
	attempt, err := s.store.Claim(ctx, id, expected)
	if err != nil {
		if errors.Is(err, session.ErrPending) || errors.Is(err, session.ErrConflict) || errors.Is(err, session.ErrClarificationRequired) {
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
	if definition.Simulation == "mock-v1" {
		_, events, _, readErr := s.store.ReadEventBatch(ctx, id, 0)
		if readErr != nil {
			return state, readErr
		}
		failed := false
		for _, event := range events {
			if event.Type == "session_rewound" {
				failed = false
				continue
			}
			if event.Type == "failure_diagnostic" && json.Valid(event.Data) {
				var diagnostic struct {
					Code string `json:"code"`
				}
				_ = json.Unmarshal(event.Data, &diagnostic)
				failed = failed || diagnostic.Code == "demo_failure"
			}
		}
		agent = mockAgent(failed)
	} else if s.external {
		agent = journalAgent(attempt, agent)
	} else if agent == nil {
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
	var contextOverride []workflow.ContextMessage
	if len(attempt.Context) > 0 && string(attempt.Context) != "[]" {
		if err := json.Unmarshal(attempt.Context, &contextOverride); err != nil {
			return state, fmt.Errorf("decode checkpoint context: %w", err)
		}
	}
	operationID, err := newOperationID()
	if err != nil {
		return state, fmt.Errorf("create operation ID: %w", err)
	}
	var observe func(workflow.OutputDelta)
	if s.hasOutputSubscribers(id) {
		var finish func()
		observe, finish = s.outputs.operation(id, operationID, state.Revision)
		defer finish()
	}
	result, runErr := graph.RunWithPlanContextObserved(ctx, attempt.Checkpoint, attempt.Messages, attempt.MessageSources, contextOverride, agent,
		func(ctx context.Context, node workflow.Node, step int) (workflow.CommandResult, error) {
			if s.hosted != nil {
				call := ExternalCall{Session: attempt.Session, Step: step, Key: fmt.Sprintf("%d:%s", step, node.ID)}
				return runActionWithExecutor(context.WithValue(ctx, externalKey{}, call), attempt, node, step, s.hosted.Command)
			}
			return runAction(ctx, attempt, node, step)
		}, acceptedPlan, attempt.PlanResponse, attempt.PlanContext,
		func(ctx context.Context, plan []workflow.PlanStep, response, planContext string) error {
			stored := make([]session.PlanStep, len(plan))
			for i, item := range plan {
				stored[i] = session.PlanStep{ID: item.ID, Title: item.Title}
			}
			return attempt.SavePlan(ctx, stored, response, planContext)
		}, operationID, observe)
	if runErr != nil {
		if errors.Is(runErr, errMockFailure) {
			events := make([]session.Event, 0, len(result.Events)+2)
			for _, event := range result.Events {
				events = append(events, session.Event{Type: event.Type, NodeID: event.NodeID, Step: event.Step, Data: event.Data})
			}
			message := "模拟失败：这是预设演示，请用 /retry 授权后再 /continue。"
			events = append(events, diagnosticEvent(result.Events, "demo_failure", message), session.Event{Type: "failed"})
			committed, commitErr := attempt.Commit(ctx, "failed", attempt.Checkpoint, events)
			if commitErr != nil {
				return state, commitErr
			}
			committed.Diagnostic = message
			return committed, fmt.Errorf("%w: %s", ErrExecutionFailed, message)
		}
		var question *workflow.ClarificationRequest
		if errors.As(runErr, &question) {
			return attempt.CommitClarification(ctx, question.NodeID, question.Step, question.Question)
		}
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
			if errors.Is(runErr, modeladapter.ErrModelTimeout) || errors.Is(runErr, modeladapter.ErrSpecialist) || errors.Is(runErr, modeladapter.ErrModelRequest) || errors.Is(runErr, modeladapter.ErrReadTool) {
				code, message := "model_timeout", ""
				if errors.Is(runErr, modeladapter.ErrSpecialist) {
					code = "specialist_failed"
				}
				if errors.Is(runErr, modeladapter.ErrModelRequest) {
					code = "model_request_failed"
				}
				if errors.Is(runErr, modeladapter.ErrReadTool) {
					code = "tool_failed"
				}
				reason := modeladapter.FailureReason(runErr)
				if code == "tool_failed" {
					message = "Read-only tool failed; check the requested file and retry explicitly."
				} else {
					message = session.ModelDiagnostic(code, reason)
				}
				failureEvent := diagnosticEvent(result.Events, code, message)
				if code != "tool_failed" {
					var data map[string]any
					_ = json.Unmarshal(failureEvent.Data, &data)
					data["reason"] = reason
					failureEvent.Data, _ = json.Marshal(data)
				}
				events := make([]session.Event, 0, len(result.Events)+2)
				for _, event := range result.Events {
					events = append(events, session.Event{Type: event.Type, NodeID: event.NodeID, Step: event.Step, Data: event.Data})
				}
				events = append(events, failureEvent, session.Event{Type: "failed"})
				committed, commitErr := attempt.Commit(ctx, "failed", attempt.Checkpoint, events)
				if commitErr != nil {
					return state, commitErr
				}
				committed.Diagnostic = message
				kind := modeladapter.ErrModelTimeout
				switch code {
				case "specialist_failed":
					kind = modeladapter.ErrSpecialist
				case "model_request_failed":
					kind = modeladapter.ErrModelRequest
				case "tool_failed":
					kind = modeladapter.ErrReadTool
				}
				return committed, fmt.Errorf("%w: %w: %s", ErrExecutionFailed, kind, message)
			}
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
	if result.Status == "pending_confirmation" {
		events = append(events, diagnosticEvent(result.Events, "pending_confirmation", "external action outcome is unknown; confirm its result or explicitly authorize retry"))
	}
	if result.Status == "failed" {
		message := commandFailureMessage(result.Events)
		events = append(events, diagnosticEvent(result.Events, "command_failed", message))
	}
	events = append(events, session.Event{Type: result.Status})
	contextData, err := json.Marshal(result.Context)
	if err != nil {
		return state, fmt.Errorf("encode checkpoint context: %w", err)
	}
	committed, err := attempt.CommitWithContext(ctx, result.Status, result.Checkpoint, contextData, events)
	if err != nil {
		if committed.ID != "" {
			return committed, err
		}
		return state, err
	}
	if committed.Status == "failed" {
		return committed, fmt.Errorf("%w: %s", ErrExecutionFailed, commandFailureMessage(result.Events))
	}
	return committed, runErr
}

func commandFailureMessage(events []workflow.Event) string {
	if len(events) > 0 && events[len(events)-1].Type == "command" {
		last := events[len(events)-1]
		var detail struct {
			Result workflow.CommandResult `json:"result"`
			StepID string                 `json:"step_id"`
		}
		if json.Unmarshal(last.Data, &detail) == nil {
			return fmt.Sprintf("command %s for step %s exited with code %d", last.NodeID, detail.StepID, detail.Result.ExitCode)
		}
	}
	return "configured command failed and stopped the workflow"
}

func diagnosticEvent(events []workflow.Event, code, message string) session.Event {
	var nodeID, stepID string
	var step int
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].NodeID != "" {
			nodeID, step = events[i].NodeID, events[i].Step
			var data struct {
				StepID string `json:"step_id"`
			}
			_ = json.Unmarshal(events[i].Data, &data)
			stepID = data.StepID
			break
		}
	}
	data, _ := json.Marshal(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		StepID  string `json:"step_id,omitempty"`
	}{code, message, stepID})
	return session.Event{Type: "failure_diagnostic", NodeID: nodeID, Step: step, Data: data}
}

// Checkpoints returns a session's immutable history checkpoints.
