package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"

	"jig/command"
)

// Agent evaluates planning, phase, and command-review prompts.
type Agent func(context.Context, AgentInput) (string, error)

// ClarificationRequest stops the invocation before another node can run.
type ClarificationRequest struct {
	Question string `json:"jig_clarification"`
	NodeID   string `json:"-"`
	Step     int    `json:"-"`
}

func (*ClarificationRequest) Error() string { return "workflow requested clarification" }

func ParseClarification(response string) *ClarificationRequest {
	var payload map[string]json.RawMessage
	var request ClarificationRequest
	if json.Unmarshal([]byte(response), &payload) != nil || len(payload) != 1 ||
		json.Unmarshal(payload["jig_clarification"], &request.Question) != nil {
		return nil
	}
	request.Question = strings.TrimSpace(request.Question)
	if request.Question == "" {
		return nil
	}
	return &request
}

// AgentInput carries a workflow prompt and the current plan-step context.
type AgentInput struct {
	NodeID      string
	Kind        string
	Prompt      string
	Step        int
	StepID      string
	StepTitle   string
	Plan        []PlanStep
	Messages    []string
	TestResult  *CommandResult
	OperationID string
	EmitOutput  func(string)
	EmitEvent   func(string, any) error
}

// OutputDelta is temporary generated text observed during one operation.
type OutputDelta struct {
	OperationID string
	NodeID      string
	Step        int
	Text        string
}

// PlanStep is one stable, ordered item in an accepted execution plan.
type PlanStep struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// FixedAgent provides deterministic responses for local workflow validation.
func FixedAgent(_ context.Context, input AgentInput) (string, error) {
	if input.Kind == KindSplit {
		if input.Step > 0 {
			return input.StepTitle, nil
		}
		return `{"steps":[{"id":"step-1","title":"Complete requested work"}]}`, nil
	}
	if input.TestResult != nil {
		return fmt.Sprintf("command exited with code %d", input.TestResult.ExitCode), nil
	}
	return fmt.Sprintf("fixed response for %s", input.Kind), nil
}

// ExecuteCommand runs one configured command for a one-based plan-step index.
type ExecuteCommand func(context.Context, Node, int) (CommandResult, error)

// CommandResult is the bounded output and status returned by the command layer.
type CommandResult = command.Result

// Result is returned to the caller for one graph invocation.
type Result struct {
	Status     string           `json:"status"`
	Checkpoint []byte           `json:"checkpoint,omitempty"`
	Events     []Event          `json:"events"`
	Context    []ContextMessage `json:"context,omitempty"`
}

// Event is a persistable workflow event emitted by this invocation.
type Event struct {
	Type   string          `json:"type"`
	NodeID string          `json:"node_id,omitempty"`
	Step   int             `json:"step,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

var ErrIncompatibleCheckpoint = errors.New("workflow checkpoint belongs to a different definition")
var ErrInvalidPlan = errors.New("invalid_plan")
var errContextInspectionComplete = errors.New("checkpoint context inspection complete")

const (
	pauseBridgeID = "__jig_pause_bridge"
	failureNodeID = "__jig_failure"
	checkpointID  = "workflow"
)

type Graph struct {
	definition Definition
	runnable   compose.Runnable[bool, bool]
}

type graphState struct {
	Version           string           `json:"version"`
	Messages          []string         `json:"messages"`
	Context           []ContextMessage `json:"context,omitempty"`
	UserMessages      []string         `json:"user_messages"`
	UserMessagesCount int              `json:"user_messages_count"`
	Step              int              `json:"step"`
	StepTitle         string           `json:"step_title"`
	StepID            string           `json:"step_id,omitempty"`
	Plan              []PlanStep       `json:"plan,omitempty"`
	PlanResponse      string           `json:"plan_response,omitempty"`
	PlanContext       string           `json:"plan_context,omitempty"`
	Failed            bool             `json:"failed"`
}

func init() {
	schema.RegisterName[graphState]("jig_workflow_graph_state_v1")
}

// Compile builds a reusable Eino Graph from a validated workflow definition.
// Per-run callbacks, checkpoints, and events live in the Run context.
func Compile(ctx context.Context, definition Definition) (*Graph, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normalized, err := normalize(definition)
	if err != nil {
		return nil, err
	}
	nodes := make(map[string]Node, len(normalized.Nodes))
	hasCommands := false
	for _, node := range normalized.Nodes {
		nodes[node.ID] = node
		hasCommands = hasCommands || node.Kind == KindCommand
	}
	planID := nodeIDOf(nodes, KindPlan)
	splitID := nodeIDOf(nodes, KindSplit)
	stepEndID := nodeIDOf(nodes, KindStepEnd)
	finishID := nodeIDOf(nodes, KindFinish)
	firstPhase := targetFor(edgesFrom(normalized.Edges, splitID), WhenNext)
	if firstPhase == "" {
		return nil, fmt.Errorf("workflow split node %q has no first phase", splitID)
	}
	phaseNext := make(map[string]string)
	for _, node := range normalized.Nodes {
		if node.Kind == KindAgent || node.Kind == KindCommand {
			phaseNext[node.ID] = targetFor(edgesFrom(normalized.Edges, node.ID), WhenNext)
		}
	}

	stateGenerator := func(ctx context.Context) *graphState {
		call, ok := callFromContext(ctx)
		if !ok {
			return &graphState{Version: normalized.Version, Step: 1}
		}
		messages := cloneStrings(call.initialMessages)
		contextMessages := make([]ContextMessage, len(messages))
		for i, message := range messages {
			var source int64
			if i < len(call.initialMessageSources) {
				source = call.initialMessageSources[i]
			}
			contextMessages[i] = ContextMessage{Text: message, Kind: ContextUser, SourceSeq: source}
		}
		userMessages := cloneStrings(messages)
		if len(call.contextOverride) > 0 {
			contextMessages = cloneContextMessages(call.contextOverride)
			messages = contextTexts(contextMessages)
			covered := contextSourceSet(contextMessages)
			for i, message := range call.initialMessages {
				if i < len(call.initialMessageSources) && covered[call.initialMessageSources[i]] {
					continue
				}
				contextMessages = append(contextMessages, ContextMessage{Text: message, Kind: ContextUser, SourceSeq: sourceSeqAt(call.initialMessageSources, i)})
				messages = append(messages, message)
			}
		}
		plan := clonePlan(call.acceptedPlan)
		if len(plan) == 0 && normalized.SchemaVersion == SchemaVersion {
			for i, title := range normalized.Steps {
				plan = append(plan, PlanStep{ID: fmt.Sprintf("step-%d", i+1), Title: title})
			}
		}
		first := PlanStep{}
		if len(plan) > 0 {
			first = plan[0]
		}
		return &graphState{
			Version: normalized.Version, Messages: cloneStrings(messages), Context: contextMessages,
			UserMessages: userMessages, UserMessagesCount: len(userMessages),
			Step: 1, StepTitle: first.Title, StepID: first.ID, Plan: plan,
			PlanResponse: call.planResponse, PlanContext: call.planContext,
		}
	}
	graph := compose.NewGraph[bool, bool](compose.WithGenLocalState(stateGenerator))

	planNode := nodes[planID]
	if err := graph.AddLambdaNode(planID, compose.InvokableLambda(func(ctx context.Context, _ bool) (bool, error) {
		return true, withRunState(ctx, func(state *graphState, call *runCall) error {
			response := call.planContext
			if !call.hasAcceptedPlan {
				input := makeAgentInput(planNode, 0, "", state.Messages, nil)
				var err error
				response, err = callAgent(ctx, call, input)
				if err != nil {
					return err
				}
			}
			state.PlanContext = response
			appendStateMessage(state, response, ContextAgent)
			return call.appendEvent("plan", planNode.ID, 0, phaseEventData{Prompt: planNode.Prompt, AgentResponse: response})
		})
	})); err != nil {
		return nil, fmt.Errorf("add plan node %q: %w", planID, err)
	}

	splitNode := nodes[splitID]
	if err := graph.AddLambdaNode(splitID, compose.InvokableLambda(func(ctx context.Context, _ bool) (bool, error) {
		return true, withRunState(ctx, func(state *graphState, call *runCall) error {
			responses := make([]string, 0, len(state.Plan))
			if call.hasAcceptedPlan {
				responses = append(responses, state.PlanResponse)
				appendStateMessage(state, state.PlanResponse, ContextAgent)
			} else if normalized.SchemaVersion == SchemaVersion {
				for i, step := range state.Plan {
					input := makeAgentInput(splitNode, i+1, step.Title, state.Messages, nil)
					response, err := callAgent(ctx, call, input)
					if err != nil {
						return err
					}
					responses = append(responses, response)
					appendStateMessage(state, response, ContextAgent)
				}
			} else {
				input := makeAgentInput(splitNode, 0, "", state.Messages, nil)
				input.Plan = clonePlan(state.Plan)
				response, err := callAgent(ctx, call, input)
				if err != nil {
					return err
				}
				steps, err := ParsePlan([]byte(response))
				if err != nil {
					call.setCallbackError(fmt.Errorf("%w: %v", ErrInvalidPlan, err))
					_ = call.appendEvent("invalid_plan", splitNode.ID, 0, map[string]string{"code": "invalid_plan", "message": err.Error()})
					return fmt.Errorf("invalid_plan: %w", err)
				}
				if call.persistPlan != nil {
					if err := call.persistPlan(ctx, steps, response, state.PlanContext); err != nil {
						return err
					}
				}
				state.Plan, state.PlanResponse = clonePlan(steps), response
				appendStateMessage(state, response, ContextAgent)
				responses = append(responses, response)
			}
			if len(state.Plan) == 0 {
				return errors.New("execution plan is empty")
			}
			state.Step = 1
			state.StepTitle, state.StepID = state.Plan[0].Title, state.Plan[0].ID
			return call.appendEvent("split", splitNode.ID, 0, splitEventData{
				Prompt: splitNode.Prompt, Steps: planTitles(state.Plan), AgentResponses: responses,
				Plan: clonePlan(state.Plan),
			})
		})
	})); err != nil {
		return nil, fmt.Errorf("add split node %q: %w", splitID, err)
	}
	for _, configuredNode := range normalized.Nodes {
		node := configuredNode
		switch node.Kind {
		case KindAgent:
			if err := graph.AddLambdaNode(node.ID, compose.InvokableLambda(func(ctx context.Context, _ bool) (bool, error) {
				return true, withRunState(ctx, func(state *graphState, call *runCall) error {
					input := makeAgentInput(node, state.Step, state.StepTitle, state.Messages, nil)
					input.StepID, input.Plan = state.StepID, clonePlan(state.Plan)
					response, err := callAgent(ctx, call, input)
					if err != nil {
						return err
					}
					appendStateMessage(state, response, ContextAgent)
					return call.appendEvent("phase", node.ID, state.Step, phaseEventData{
						Prompt: node.Prompt, AgentResponse: response, StepTitle: state.StepTitle,
					})
				})
			})); err != nil {
				return nil, fmt.Errorf("add agent node %q: %w", node.ID, err)
			}
		case KindCommand:
			if err := graph.AddLambdaNode(node.ID, compose.InvokableLambda(func(ctx context.Context, _ bool) (bool, error) {
				return true, runCommandNode(ctx, node)
			})); err != nil {
				return nil, fmt.Errorf("add command node %q: %w", node.ID, err)
			}
		}
	}

	stepEndNode := nodes[stepEndID]
	if err := graph.AddLambdaNode(stepEndID, compose.InvokableLambda(func(ctx context.Context, _ bool) (bool, error) {
		return true, withRunState(ctx, func(state *graphState, call *runCall) error {
			if state.Step < 1 || state.Step > len(state.Plan) {
				return fmt.Errorf("step_end received invalid step index %d", state.Step)
			}
			return call.appendEvent("step_completed", stepEndNode.ID, state.Step, stepCompletedData{StepTitle: state.StepTitle})
		})
	})); err != nil {
		return nil, fmt.Errorf("add step_end node %q: %w", stepEndID, err)
	}
	stepBranch := compose.NewGraphBranch(
		func(ctx context.Context, _ bool) (string, error) {
			state, err := readRunState(ctx)
			if err != nil {
				return "", err
			}
			if state.Step < len(state.Plan) {
				return pauseBridgeID, nil
			}
			return finishID, nil
		},
		map[string]bool{pauseBridgeID: true, finishID: true},
	)
	if err := graph.AddLambdaNode(pauseBridgeID, compose.InvokableLambda(func(ctx context.Context, _ bool) (bool, error) {
		return true, withRunState(ctx, func(state *graphState, _ *runCall) error {
			nextStep := state.Step + 1
			if nextStep > len(state.Plan) {
				return fmt.Errorf("pause bridge advanced beyond final step")
			}
			state.Step = nextStep
			state.StepTitle, state.StepID = state.Plan[nextStep-1].Title, state.Plan[nextStep-1].ID
			state.Failed = false
			return nil
		})
	})); err != nil {
		return nil, fmt.Errorf("add pause bridge: %w", err)
	}
	if err := graph.AddLambdaNode(finishID, compose.InvokableLambda(func(ctx context.Context, _ bool) (bool, error) {
		return true, withRunState(ctx, func(state *graphState, call *runCall) error {
			call.setStatus("completed")
			return call.appendEvent("finished", finishID, len(state.Plan), finishedData{StepsCompleted: len(state.Plan)})
		})
	})); err != nil {
		return nil, fmt.Errorf("add finish node %q: %w", finishID, err)
	}
	if hasCommands {
		if err := graph.AddLambdaNode(failureNodeID, compose.InvokableLambda(func(ctx context.Context, _ bool) (bool, error) {
			return true, withRunState(ctx, func(_ *graphState, call *runCall) error {
				call.setStatus("failed")
				return nil
			})
		})); err != nil {
			return nil, fmt.Errorf("add stop node: %w", err)
		}
	}
	if err := graph.AddEdge(compose.START, planID); err != nil {
		return nil, fmt.Errorf("connect workflow start to plan: %w", err)
	}
	if err := graph.AddEdge(planID, splitID); err != nil {
		return nil, fmt.Errorf("connect plan to split: %w", err)
	}
	if err := graph.AddEdge(splitID, firstPhase); err != nil {
		return nil, fmt.Errorf("connect split to first phase: %w", err)
	}
	for _, node := range normalized.Nodes {
		switch node.Kind {
		case KindAgent:
			if err := graph.AddEdge(node.ID, phaseNext[node.ID]); err != nil {
				return nil, fmt.Errorf("connect agent node %q: %w", node.ID, err)
			}
		case KindCommand:
			branch := compose.NewGraphBranch(
				func(ctx context.Context, _ bool) (string, error) {
					state, err := readRunState(ctx)
					if err != nil {
						return "", err
					}
					if state.Failed {
						return failureNodeID, nil
					}
					return phaseNext[node.ID], nil
				},
				map[string]bool{phaseNext[node.ID]: true, failureNodeID: true},
			)
			if err := graph.AddBranch(node.ID, branch); err != nil {
				return nil, fmt.Errorf("add command failure branch %q: %w", node.ID, err)
			}
		}
	}
	if err := graph.AddBranch(stepEndID, stepBranch); err != nil {
		return nil, fmt.Errorf("add step_end branch: %w", err)
	}
	if err := graph.AddEdge(pauseBridgeID, firstPhase); err != nil {
		return nil, fmt.Errorf("connect pause bridge to first phase: %w", err)
	}
	if err := graph.AddEdge(finishID, compose.END); err != nil {
		return nil, fmt.Errorf("connect finish node: %w", err)
	}
	if hasCommands {
		if err := graph.AddEdge(failureNodeID, compose.END); err != nil {
			return nil, fmt.Errorf("connect failure node: %w", err)
		}
	}

	runnable, err := graph.Compile(ctx,
		compose.WithGraphName("jig-workflow"),
		compose.WithCheckPointStore(contextCheckpointStore{}),
		compose.WithInterruptBeforeNodes([]string{pauseBridgeID}),
		compose.WithMaxRunSteps(len(normalized.Nodes)+16),
	)
	if err != nil {
		return nil, fmt.Errorf("compile Eino workflow graph: %w", err)
	}
	return &Graph{definition: normalized, runnable: runnable}, nil
}

// Run executes the graph to the next plan-step boundary, completion, or failure.
// The returned checkpoint is opaque and belongs to the caller to commit alongside events.
func (g *Graph) Run(ctx context.Context, checkpoint []byte, messages []string, agent Agent, execute ExecuteCommand) (Result, error) {
	return g.RunWithPlan(ctx, checkpoint, messages, agent, execute, nil, "", "", nil)
}

// RunWithPlan resumes an accepted plan independently of the Eino checkpoint.
func (g *Graph) RunWithPlan(ctx context.Context, checkpoint []byte, messages []string, agent Agent, execute ExecuteCommand, accepted []PlanStep, planResponse, planContext string, persist func(context.Context, []PlanStep, string, string) error) (Result, error) {
	return g.RunWithPlanContext(ctx, checkpoint, messages, nil, nil, agent, execute, accepted, planResponse, planContext, persist)
}

// RunWithPlanContext resumes an accepted plan with message identities and
// optional compressed context metadata stored alongside its checkpoint.
func (g *Graph) RunWithPlanContext(ctx context.Context, checkpoint []byte, messages []string, messageSources []int64, contextOverride []ContextMessage, agent Agent, execute ExecuteCommand, accepted []PlanStep, planResponse, planContext string, persist func(context.Context, []PlanStep, string, string) error) (Result, error) {
	return g.RunWithPlanContextObserved(ctx, checkpoint, messages, messageSources, contextOverride, agent, execute, accepted, planResponse, planContext, persist, "", nil)
}

// RunWithPlanContextObserved is RunWithPlanContext with an optional transient output observer.
func (g *Graph) RunWithPlanContextObserved(ctx context.Context, checkpoint []byte, messages []string, messageSources []int64, contextOverride []ContextMessage, agent Agent, execute ExecuteCommand, accepted []PlanStep, planResponse, planContext string, persist func(context.Context, []PlanStep, string, string) error, operationID string, observe func(OutputDelta)) (Result, error) {
	return g.runWithPlanContext(ctx, checkpoint, messages, messageSources, contextOverride, agent, execute, accepted, planResponse, planContext, persist, false, operationID, observe)
}

// InspectContext restores an opaque Eino checkpoint and extracts its message
// provenance. A StateModifier sentinel stops the invocation before any node runs.
func (g *Graph) InspectContext(ctx context.Context, checkpoint []byte, messages []string, messageSources []int64, accepted []PlanStep, planResponse, planContext string) ([]ContextMessage, error) {
	if len(checkpoint) == 0 {
		return nil, errors.New("checkpoint bytes are required for context inspection")
	}
	result, err := g.runWithPlanContext(ctx, checkpoint, messages, messageSources, nil, FixedAgent, nil, accepted, planResponse, planContext, nil, true, "", nil)
	if err != nil {
		return nil, err
	}
	if result.Status != "inspected" {
		return nil, fmt.Errorf("checkpoint inspection returned status %q", result.Status)
	}
	return cloneContextMessages(result.Context), nil
}

func (g *Graph) runWithPlanContext(ctx context.Context, checkpoint []byte, messages []string, messageSources []int64, contextOverride []ContextMessage, agent Agent, execute ExecuteCommand, accepted []PlanStep, planResponse, planContext string, persist func(context.Context, []PlanStep, string, string) error, inspectOnly bool, operationID string, observe func(OutputDelta)) (Result, error) {
	if g == nil || g.runnable == nil {
		return Result{Status: "failed"}, errors.New("workflow graph is not compiled")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if agent == nil {
		agent = FixedAgent
	}
	store := newCallCheckpointStore()
	call := &runCall{
		agent: agent, execute: execute,
		initialMessages: cloneStrings(messages), hasInitialMessages: messages != nil,
		initialMessageSources: cloneInt64s(messageSources), contextOverride: cloneContextMessages(contextOverride),
		inspectOnly:       inspectOnly,
		definitionVersion: g.definition.Version,
		acceptedPlan:      clonePlan(accepted), planResponse: planResponse, planContext: planContext,
		persistPlan: persist, hasAcceptedPlan: len(accepted) > 0,
		operationID: operationID, observeOutput: observe,
	}
	ctx = context.WithValue(ctx, runCallContextKey{}, call)
	ctx = context.WithValue(ctx, checkpointStoreContextKey{}, store)
	if len(checkpoint) > 0 {
		store.set(checkpointID, checkpoint)
	}
	options := []compose.Option{compose.WithCheckPointID(checkpointID)}
	if len(checkpoint) > 0 {
		options = append(options, compose.WithStateModifier(func(_ context.Context, _ compose.NodePath, value any) error {
			state, ok := value.(*graphState)
			if !ok {
				return fmt.Errorf("checkpoint has state type %T, expected *workflow.graphState", value)
			}
			if state.Version != g.definition.Version {
				return fmt.Errorf("%w: checkpoint=%s graph=%s", ErrIncompatibleCheckpoint, state.Version, g.definition.Version)
			}
			// Historical v1 checkpoints predate structured plan fields. Rebuild the
			// same deterministic IDs from their pinned v1 snapshot before resuming.
			if len(state.Plan) == 0 && g.definition.SchemaVersion == SchemaVersion {
				for i, title := range g.definition.Steps {
					state.Plan = append(state.Plan, PlanStep{ID: fmt.Sprintf("step-%d", i+1), Title: title})
				}
			}
			if state.Step > 0 && state.Step <= len(state.Plan) && state.StepID == "" {
				state.StepID, state.StepTitle = state.Plan[state.Step-1].ID, state.Plan[state.Step-1].Title
			}
			if call.hasInitialMessages {
				if len(call.initialMessages) < state.UserMessagesCount {
					return fmt.Errorf("caller message history shrank from %d to %d messages", state.UserMessagesCount, len(call.initialMessages))
				}
				for i := 0; i < state.UserMessagesCount; i++ {
					if call.initialMessages[i] != state.UserMessages[i] {
						return fmt.Errorf("caller message history changed at index %d", i)
					}
				}
				oldUserCount := state.UserMessagesCount
				if len(state.Context) != len(state.Messages) {
					legacy, legacyErr := reconstructLegacyContext(state.Messages, state.UserMessages, call.initialMessageSources[:minInt(oldUserCount, len(call.initialMessageSources))])
					if legacyErr == nil {
						state.Context = legacy
					}
				}
				contextValid := len(state.Context) == len(state.Messages)
				if len(call.contextOverride) > 0 {
					state.Context = cloneContextMessages(call.contextOverride)
					state.Messages = contextTexts(state.Context)
					contextValid = true
				}
				covered := contextSourceSet(state.Context)
				for i, message := range call.initialMessages[oldUserCount:] {
					state.UserMessages = append(state.UserMessages, message)
					if contextValid {
						source := sourceSeqAt(call.initialMessageSources, oldUserCount+i)
						if source > 0 && covered[source] {
							continue
						}
						state.Messages = append(state.Messages, message)
						state.Context = append(state.Context, ContextMessage{Text: message, Kind: ContextUser, SourceSeq: source})
					} else {
						state.Messages = append(state.Messages, message)
					}
				}
				state.UserMessagesCount = len(call.initialMessages)
			}
			if call.inspectOnly {
				if len(state.Context) != len(state.Messages) {
					call.setInspectError(errors.New("legacy checkpoint message provenance is ambiguous"))
				} else {
					for _, item := range state.Context {
						if item.Kind == ContextUser && item.SourceSeq <= 0 {
							call.setInspectError(errors.New("legacy checkpoint user message has no source event"))
							break
						}
					}
				}
				call.saveContext(state.Context)
				return errContextInspectionComplete
			}
			return nil
		}))
	}
	output, invokeErr := g.runnable.Invoke(ctx, false, options...)
	events := call.eventsSnapshot()
	if call.inspectOnly && errors.Is(invokeErr, errContextInspectionComplete) {
		if inspectErr := call.inspectionError(); inspectErr != nil {
			return Result{Status: "failed"}, inspectErr
		}
		return Result{Status: "inspected", Context: call.contextCopy()}, nil
	}
	if callbackErr := call.callbackError(); callbackErr != nil {
		return Result{Status: "failed", Events: events}, fmt.Errorf("workflow callback: %w", callbackErr)
	}
	if _, interrupted := compose.ExtractInterruptInfo(invokeErr); interrupted {
		data, _ := store.get(checkpointID)
		if len(data) == 0 {
			return Result{Status: "failed", Events: events}, errors.New("Eino interrupted without writing a checkpoint")
		}
		result := Result{Status: "paused", Checkpoint: data, Events: events}
		result.Context = call.contextCopy()
		return result, nil
	}
	if invokeErr != nil {
		return Result{Status: "failed", Events: events}, fmt.Errorf("invoke Eino workflow graph: %w", invokeErr)
	}
	status := call.resultStatus()
	if status == "failed" {
		return Result{Status: "failed", Events: events}, nil
	}
	if status != "completed" {
		return Result{Status: "failed", Events: events}, fmt.Errorf("Eino graph ended without a terminal status (output %T)", output)
	}
	result := Result{Status: "completed", Events: events}
	result.Context = call.contextCopy()
	return result, nil
}

func edgesFrom(edges []Edge, from string) []Edge {
	var result []Edge
	for _, edge := range edges {
		if edge.From == from {
			result = append(result, edge)
		}
	}
	return result
}

type phaseEventData struct {
	Prompt        string `json:"prompt"`
	AgentResponse string `json:"agent_response"`
	StepTitle     string `json:"step_title,omitempty"`
}

type splitEventData struct {
	Prompt         string     `json:"prompt"`
	Steps          []string   `json:"steps"`
	AgentResponses []string   `json:"agent_responses"`
	Plan           []PlanStep `json:"plan,omitempty"`
}

type commandEventData struct {
	Result        CommandResult `json:"result"`
	Prompt        string        `json:"prompt"`
	AgentResponse string        `json:"agent_response"`
	StepTitle     string        `json:"step_title,omitempty"`
	StepID        string        `json:"step_id,omitempty"`
}

type stepCompletedData struct {
	StepTitle string `json:"step_title"`
}

type finishedData struct {
	StepsCompleted int `json:"steps_completed"`
}

func makeAgentInput(node Node, step int, title string, messages []string, result *CommandResult) AgentInput {
	return AgentInput{
		NodeID: node.ID, Kind: node.Kind, Prompt: node.Prompt,
		Step: step, StepTitle: title, Messages: cloneStrings(messages), TestResult: result,
	}
}

// ParsePlan strictly decodes and validates one structured split response.
func ParsePlan(data []byte) ([]PlanStep, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var result struct {
		Steps []PlanStep `json:"steps"`
	}
	if err := decoder.Decode(&result); err != nil {
		return nil, fmt.Errorf("decode plan JSON: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("plan JSON has multiple top-level values")
		}
		return nil, fmt.Errorf("decode trailing plan JSON: %w", err)
	}
	if len(result.Steps) == 0 {
		return nil, errors.New("steps must contain at least one item")
	}
	seen := make(map[string]bool, len(result.Steps))
	for i := range result.Steps {
		step := &result.Steps[i]
		step.ID, step.Title = strings.TrimSpace(step.ID), strings.TrimSpace(step.Title)
		if !validID(step.ID) {
			return nil, fmt.Errorf("steps[%d].id must be a valid non-empty ID", i)
		}
		if seen[step.ID] {
			return nil, fmt.Errorf("steps[%d].id %q is duplicated", i, step.ID)
		}
		seen[step.ID] = true
		if step.Title == "" {
			return nil, fmt.Errorf("steps[%d].title must be non-empty", i)
		}
		if strings.IndexByte(step.Title, 0) >= 0 {
			return nil, fmt.Errorf("steps[%d].title contains a NUL byte", i)
		}
	}
	return result.Steps, nil
}

func clonePlan(plan []PlanStep) []PlanStep {
	if plan == nil {
		return nil
	}
	return append([]PlanStep(nil), plan...)
}

func planTitles(plan []PlanStep) []string {
	titles := make([]string, len(plan))
	for i, step := range plan {
		titles[i] = step.Title
	}
	return titles
}

func withRunState(ctx context.Context, fn func(*graphState, *runCall) error) error {
	return compose.ProcessState[*graphState](ctx, func(_ context.Context, state *graphState) error {
		call, ok := callFromContext(ctx)
		if !ok {
			return errors.New("workflow run context is missing")
		}
		if state.Version == "" {
			state.Version = call.definitionVersion
		}
		if state.Version != call.definitionVersion {
			return fmt.Errorf("%w: checkpoint=%s graph=%s", ErrIncompatibleCheckpoint, state.Version, call.definitionVersion)
		}
		err := fn(state, call)
		call.saveContext(state.Context)
		return err
	})
}

func readRunState(ctx context.Context) (graphState, error) {
	var snapshot graphState
	err := compose.ProcessState[*graphState](ctx, func(_ context.Context, state *graphState) error {
		snapshot = *state
		snapshot.Messages = cloneStrings(state.Messages)
		return nil
	})
	if err != nil {
		return graphState{}, err
	}
	return snapshot, nil
}

func callAgent(ctx context.Context, call *runCall, input AgentInput) (string, error) {
	input.OperationID = call.operationID
	input.EmitEvent = func(kind string, data any) error {
		return call.appendEvent(kind, input.NodeID, input.Step, data)
	}
	if call.observeOutput != nil {
		input.EmitOutput = func(text string) {
			if text != "" {
				call.observeOutput(OutputDelta{OperationID: call.operationID, NodeID: input.NodeID, Step: input.Step, Text: text})
			}
		}
	}
	response, err := call.agent(ctx, input)
	if err == nil {
		request := ParseClarification(response)
		if request == nil {
			return response, nil
		}
		err = request
	}
	var request *ClarificationRequest
	if errors.As(err, &request) && strings.TrimSpace(request.Question) != "" {
		question := &ClarificationRequest{Question: strings.TrimSpace(request.Question), NodeID: input.NodeID, Step: input.Step}
		call.setCallbackError(question)
		return "", question
	}
	wrapped := fmt.Errorf("agent node %q: %w", input.NodeID, err)
	call.setCallbackError(wrapped)
	_ = call.appendEvent("callback_failed", input.NodeID, input.Step, struct {
		StepID  string `json:"step_id,omitempty"`
		Message string `json:"message"`
	}{input.StepID, "agent callback failed; see failure diagnostic"})
	return "", wrapped
}

func runCommandNode(ctx context.Context, node Node) error {
	return withRunState(ctx, func(state *graphState, call *runCall) error {
		if call.execute == nil {
			err := fmt.Errorf("command node %q has no executor", node.ID)
			call.setCallbackError(err)
			return err
		}
		result, executeErr := call.execute(ctx, cloneNode(node), state.Step)
		if executeErr != nil {
			if result.Error == "" {
				result.Error = executeErr.Error()
			}
			if eventErr := call.appendEvent("command", node.ID, state.Step, commandEventData{
				Result: result, Prompt: node.Prompt, AgentResponse: "", StepTitle: state.StepTitle, StepID: state.StepID,
			}); eventErr != nil {
				call.setCallbackError(eventErr)
				return eventErr
			}
			wrapped := fmt.Errorf("execute command node %q: %w", node.ID, executeErr)
			call.setCallbackError(wrapped)
			return wrapped
		}
		resultForAgent := result
		input := makeAgentInput(node, state.Step, state.StepTitle, state.Messages, &resultForAgent)
		input.StepID, input.Plan = state.StepID, clonePlan(state.Plan)
		response, agentErr := callAgent(ctx, call, input)
		if agentErr != nil {
			if eventErr := call.appendEvent("command", node.ID, state.Step, commandEventData{
				Result: result, Prompt: node.Prompt, AgentResponse: "", StepTitle: state.StepTitle, StepID: state.StepID,
			}); eventErr != nil {
				call.setCallbackError(errors.Join(agentErr, eventErr))
			}
			return agentErr
		}
		if err := call.appendEvent("command", node.ID, state.Step, commandEventData{
			Result: result, Prompt: node.Prompt, AgentResponse: response, StepTitle: state.StepTitle, StepID: state.StepID,
		}); err != nil {
			call.setCallbackError(err)
			return err
		}
		appendStateMessage(state, response, ContextAgent)
		state.Failed = result.ExitCode != 0 && node.OnFailure == "stop"
		return nil
	})
}

func cloneNode(node Node) Node {
	node.Argv = cloneStrings(node.Argv)
	return node
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append([]string{}, values...)
}
