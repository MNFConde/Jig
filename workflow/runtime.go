package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

// Agent evaluates planning, phase, and command-review prompts.
type Agent func(context.Context, AgentInput) (string, error)

// AgentInput carries a workflow prompt and the current plan-step context.
type AgentInput struct {
	NodeID     string
	Kind       string
	Prompt     string
	Step       int
	StepTitle  string
	Messages   []string
	TestResult *CommandResult
}

// FixedAgent provides deterministic responses for local workflow validation.
func FixedAgent(_ context.Context, input AgentInput) (string, error) {
	if input.Kind == KindSplit {
		return input.StepTitle, nil
	}
	if input.TestResult != nil {
		return fmt.Sprintf("command exited with code %d", input.TestResult.ExitCode), nil
	}
	return fmt.Sprintf("fixed response for %s", input.Kind), nil
}

// ExecuteCommand runs one configured command for a one-based plan-step index.
type ExecuteCommand func(context.Context, Node, int) (CommandResult, error)

// CommandResult is the bounded output and status returned by the command layer.
type CommandResult struct {
	ExitCode        int    `json:"exit_code"`
	Stdout          string `json:"stdout"`
	Stderr          string `json:"stderr"`
	StdoutTruncated bool   `json:"stdout_truncated"`
	StderrTruncated bool   `json:"stderr_truncated"`
	Error           string `json:"error,omitempty"`
}

// Result is returned to the caller for one graph invocation.
type Result struct {
	Status     string  `json:"status"`
	Checkpoint []byte  `json:"checkpoint,omitempty"`
	Events     []Event `json:"events"`
}

// Event is a persistable workflow event emitted by this invocation.
type Event struct {
	Type   string          `json:"type"`
	NodeID string          `json:"node_id,omitempty"`
	Step   int             `json:"step,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

var ErrIncompatibleCheckpoint = errors.New("workflow checkpoint belongs to a different definition")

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
	Version           string   `json:"version"`
	Messages          []string `json:"messages"`
	UserMessages      []string `json:"user_messages"`
	UserMessagesCount int      `json:"user_messages_count"`
	Step              int      `json:"step"`
	StepTitle         string   `json:"step_title"`
	Failed            bool     `json:"failed"`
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
		return &graphState{
			Version: normalized.Version, Messages: cloneStrings(messages),
			UserMessages: messages, UserMessagesCount: len(messages),
			Step: 1, StepTitle: normalized.Steps[0],
		}
	}
	graph := compose.NewGraph[bool, bool](compose.WithGenLocalState(stateGenerator))

	planNode := nodes[planID]
	if err := graph.AddLambdaNode(planID, compose.InvokableLambda(func(ctx context.Context, _ bool) (bool, error) {
		return true, withRunState(ctx, func(state *graphState, call *runCall) error {
			input := makeAgentInput(planNode, 0, "", state.Messages, nil)
			response, err := callAgent(ctx, call, input)
			if err != nil {
				return err
			}
			state.Messages = append(state.Messages, response)
			return call.appendEvent("plan", planNode.ID, 0, phaseEventData{Prompt: planNode.Prompt, AgentResponse: response})
		})
	})); err != nil {
		return nil, fmt.Errorf("add plan node %q: %w", planID, err)
	}

	splitNode := nodes[splitID]
	if err := graph.AddLambdaNode(splitID, compose.InvokableLambda(func(ctx context.Context, _ bool) (bool, error) {
		return true, withRunState(ctx, func(state *graphState, call *runCall) error {
			responses := make([]string, 0, len(normalized.Steps))
			for i, title := range normalized.Steps {
				input := makeAgentInput(splitNode, i+1, title, state.Messages, nil)
				response, err := callAgent(ctx, call, input)
				if err != nil {
					return err
				}
				responses = append(responses, response)
				state.Messages = append(state.Messages, response)
			}
			state.Step = 1
			state.StepTitle = normalized.Steps[0]
			return call.appendEvent("split", splitNode.ID, 0, splitEventData{
				Prompt: splitNode.Prompt, Steps: cloneStrings(normalized.Steps), AgentResponses: responses,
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
					response, err := callAgent(ctx, call, input)
					if err != nil {
						return err
					}
					state.Messages = append(state.Messages, response)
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
			if state.Step < 1 || state.Step > len(normalized.Steps) {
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
			if state.Step < len(normalized.Steps) {
				return pauseBridgeID, nil
			}
			return finishID, nil
		},
		map[string]bool{pauseBridgeID: true, finishID: true},
	)
	if err := graph.AddLambdaNode(pauseBridgeID, compose.InvokableLambda(func(ctx context.Context, _ bool) (bool, error) {
		return true, withRunState(ctx, func(state *graphState, _ *runCall) error {
			nextStep := state.Step + 1
			if nextStep > len(normalized.Steps) {
				return fmt.Errorf("pause bridge advanced beyond final step")
			}
			state.Step = nextStep
			state.StepTitle = normalized.Steps[nextStep-1]
			state.Failed = false
			return nil
		})
	})); err != nil {
		return nil, fmt.Errorf("add pause bridge: %w", err)
	}
	if err := graph.AddLambdaNode(finishID, compose.InvokableLambda(func(ctx context.Context, _ bool) (bool, error) {
		return true, withRunState(ctx, func(state *graphState, call *runCall) error {
			call.setStatus("completed")
			return call.appendEvent("finished", finishID, len(normalized.Steps), finishedData{StepsCompleted: len(normalized.Steps)})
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
		definitionVersion: g.definition.Version,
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
			if call.hasInitialMessages {
				if len(call.initialMessages) < state.UserMessagesCount {
					return fmt.Errorf("caller message history shrank from %d to %d messages", state.UserMessagesCount, len(call.initialMessages))
				}
				for i := 0; i < state.UserMessagesCount; i++ {
					if call.initialMessages[i] != state.UserMessages[i] {
						return fmt.Errorf("caller message history changed at index %d", i)
					}
				}
				for _, message := range call.initialMessages[state.UserMessagesCount:] {
					state.UserMessages = append(state.UserMessages, message)
					state.Messages = append(state.Messages, message)
				}
				state.UserMessagesCount = len(call.initialMessages)
			}
			return nil
		}))
	}
	output, invokeErr := g.runnable.Invoke(ctx, false, options...)
	events := call.eventsSnapshot()
	if callbackErr := call.callbackError(); callbackErr != nil {
		return Result{Status: "failed", Events: events}, fmt.Errorf("workflow callback: %w", callbackErr)
	}
	if _, interrupted := compose.ExtractInterruptInfo(invokeErr); interrupted {
		data, _ := store.get(checkpointID)
		if len(data) == 0 {
			return Result{Status: "failed", Events: events}, errors.New("Eino interrupted without writing a checkpoint")
		}
		return Result{Status: "paused", Checkpoint: data, Events: events}, nil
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
	return Result{Status: "completed", Events: events}, nil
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
	Prompt         string   `json:"prompt"`
	Steps          []string `json:"steps"`
	AgentResponses []string `json:"agent_responses"`
}

type commandEventData struct {
	Result        CommandResult `json:"result"`
	Prompt        string        `json:"prompt"`
	AgentResponse string        `json:"agent_response"`
	StepTitle     string        `json:"step_title,omitempty"`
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
		return fn(state, call)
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
	response, err := call.agent(ctx, input)
	if err == nil {
		return response, nil
	}
	wrapped := fmt.Errorf("agent node %q: %w", input.NodeID, err)
	call.setCallbackError(wrapped)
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
				Result: result, Prompt: node.Prompt, AgentResponse: "", StepTitle: state.StepTitle,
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
		response, agentErr := callAgent(ctx, call, input)
		if agentErr != nil {
			if eventErr := call.appendEvent("command", node.ID, state.Step, commandEventData{
				Result: result, Prompt: node.Prompt, AgentResponse: "", StepTitle: state.StepTitle,
			}); eventErr != nil {
				call.setCallbackError(errors.Join(agentErr, eventErr))
			}
			return agentErr
		}
		if err := call.appendEvent("command", node.ID, state.Step, commandEventData{
			Result: result, Prompt: node.Prompt, AgentResponse: response, StepTitle: state.StepTitle,
		}); err != nil {
			call.setCallbackError(err)
			return err
		}
		state.Messages = append(state.Messages, response)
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
