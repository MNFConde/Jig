package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestAgentOnlyWorkflowPausesAtCheckpointBridgeAndCompletes(t *testing.T) {
	definition, err := Parse(mustJSON(t, testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review the current step."})))
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Compile(context.Background(), definition)
	if err != nil {
		t.Fatalf("compile agent-only workflow: %v", err)
	}

	var mu sync.Mutex
	var inputs []AgentInput
	agent := func(_ context.Context, input AgentInput) (string, error) {
		mu.Lock()
		inputs = append(inputs, input)
		mu.Unlock()
		if input.Kind == KindSplit {
			return input.StepTitle, nil
		}
		return fmt.Sprintf("response:%s:%d", input.NodeID, input.Step), nil
	}

	first, err := graph.Run(context.Background(), nil, []string{"user one"}, agent, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != "paused" || len(first.Checkpoint) == 0 {
		t.Fatalf("first invocation = status %q, checkpoint bytes %d", first.Status, len(first.Checkpoint))
	}
	if got, want := eventTypes(first.Events), []string{"plan", "split", "phase", "step_completed"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("first event order = %v, want %v", got, want)
	}
	if first.Events[0].Step != 0 || first.Events[1].Step != 0 || first.Events[2].Step != 1 || first.Events[3].Step != 1 {
		t.Fatalf("unexpected event step indexes: %+v", first.Events)
	}

	second, err := graph.Run(context.Background(), first.Checkpoint, []string{"user one", "user two"}, agent, nil)
	if err != nil {
		t.Fatal(err)
	}
	if second.Status != "completed" || second.Checkpoint != nil {
		t.Fatalf("final invocation = status %q, checkpoint %d bytes", second.Status, len(second.Checkpoint))
	}
	if got, want := eventTypes(second.Events), []string{"phase", "step_completed", "finished"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("second event order = %v, want %v", got, want)
	}
	if second.Events[0].Step != 2 || second.Events[1].Step != 2 || second.Events[2].NodeID != "finish" || second.Events[2].Step != 2 {
		t.Fatalf("unexpected final-step events: %+v", second.Events)
	}
	if prompt := eventPrompt(t, second.Events[0]); prompt != "Review the current step." {
		t.Fatalf("review prompt not included in phase event: %q", prompt)
	}
	if countEventType(first.Events, "plan") != 1 || countEventType(second.Events, "plan") != 0 || countEventType(second.Events, "split") != 0 {
		t.Fatalf("plan/split ran again on resume: first=%v second=%v", eventTypes(first.Events), eventTypes(second.Events))
	}

	mu.Lock()
	var secondReview AgentInput
	for _, input := range inputs {
		if input.NodeID == "review" && input.Step == 2 {
			secondReview = input
		}
	}
	wantMessages := []string{"user one", "response:plan:0", "first", "second", "response:review:1", "user two"}
	if !reflect.DeepEqual(secondReview.Messages, wantMessages) {
		mu.Unlock()
		t.Fatalf("resume messages = %#v, want preserved agent history plus appended user message %#v", secondReview.Messages, wantMessages)
	}
	mu.Unlock()

	wrongDefinition := definition
	wrongDefinition.Nodes = append([]Node(nil), definition.Nodes...)
	for i := range wrongDefinition.Nodes {
		if wrongDefinition.Nodes[i].ID == "review" {
			wrongDefinition.Nodes[i].ID = "review_renamed"
		}
	}
	for i := range wrongDefinition.Edges {
		if wrongDefinition.Edges[i].From == "review" {
			wrongDefinition.Edges[i].From = "review_renamed"
		}
		if wrongDefinition.Edges[i].To == "review" {
			wrongDefinition.Edges[i].To = "review_renamed"
		}
	}
	wrongGraph, err := Compile(context.Background(), wrongDefinition)
	if err != nil {
		t.Fatal(err)
	}
	wrong, wrongErr := wrongGraph.Run(context.Background(), first.Checkpoint, []string{"user one"}, agent, nil)
	if wrongErr == nil || wrong.Status != "failed" || len(wrong.Events) != 0 {
		t.Fatalf("renamed topology restore = %+v, err %v; expected pre-node failure", wrong, wrongErr)
	}
	resumed, err := graph.Run(context.Background(), first.Checkpoint, []string{"user one"}, agent, nil)
	if err != nil || resumed.Status != "completed" {
		t.Fatalf("pinned original graph did not restore checkpoint: result=%+v err=%v", resumed, err)
	}
}

func TestGeneratedPlanRunsAndResumesInSavedOrder(t *testing.T) {
	d := testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review."})
	d.SchemaVersion, d.Steps = GeneratedPlanSchemaVersion, nil
	d, err := normalize(d)
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Compile(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	var splitCalls int
	var phases []AgentInput
	agent := func(_ context.Context, input AgentInput) (string, error) {
		switch input.Kind {
		case KindSplit:
			splitCalls++
			return `{"steps":[{"id":"inspect","title":"Inspect"},{"id":"verify","title":"Verify"}]}`, nil
		case KindAgent:
			phases = append(phases, input)
		}
		return "ok", nil
	}
	first, err := graph.Run(context.Background(), nil, []string{"task"}, agent, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != "paused" {
		t.Fatalf("first status = %q", first.Status)
	}
	if got := eventTypes(first.Events); !reflect.DeepEqual(got, []string{"plan", "split", "phase", "step_completed"}) {
		t.Fatalf("events = %v", got)
	}
	second, err := graph.Run(context.Background(), first.Checkpoint, []string{"task"}, agent, nil)
	if err != nil {
		t.Fatal(err)
	}
	if second.Status != "completed" {
		t.Fatalf("second status = %q", second.Status)
	}
	if splitCalls != 1 || len(phases) != 2 {
		t.Fatalf("split calls=%d phases=%d", splitCalls, len(phases))
	}
	if phases[0].StepID != "inspect" || phases[1].StepID != "verify" {
		t.Fatalf("phase order/IDs = %+v", phases)
	}
	for _, input := range phases {
		if len(input.Plan) != 2 || input.Plan[0].ID != "inspect" || input.Plan[1].ID != "verify" {
			t.Fatalf("phase plan = %+v", input.Plan)
		}
	}
}

func TestParsePlanRejectsInvalidStructuredPlans(t *testing.T) {
	for _, raw := range []string{
		`{"steps":[]}`,
		`{"steps":[{"id":"x","title":"one"},{"id":"x","title":"two"}]}`,
		`{"steps":[{"id":"x","title":" "}]}`,
		`{"steps":[{"id":"x","title":"one","extra":true}]}`,
		`{"steps":[{"id":"bad id","title":"one"}]}`,
		`{"steps":[{"id":"x","title":"one"}]} {}`,
	} {
		if _, err := ParsePlan([]byte(raw)); err == nil {
			t.Errorf("ParsePlan(%s) succeeded", raw)
		}
	}
}

func TestCommandResultReachesAgentAndFailurePoliciesApply(t *testing.T) {
	base := testDefinition(
		Node{ID: "test", Kind: KindCommand, Prompt: "Review the command result.", Argv: []string{"sh", "-c", "exit 7"}, OnFailure: "stop", TimeoutMS: 1234},
		Node{ID: "review", Kind: KindAgent, Prompt: "Review the next phase."},
	)
	definition, err := Parse(mustJSON(t, base))
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Compile(context.Background(), definition)
	if err != nil {
		t.Fatal(err)
	}
	want := CommandResult{ExitCode: 7, Stdout: "line\n", Stderr: "problem", StdoutTruncated: true, StderrTruncated: false}
	var commandInput AgentInput
	result, err := graph.Run(context.Background(), nil, []string{"task"}, func(_ context.Context, input AgentInput) (string, error) {
		if input.Kind == KindCommand {
			commandInput = input
		}
		if input.Kind == KindSplit {
			return input.StepTitle, nil
		}
		return "checked", nil
	}, func(ctx context.Context, node Node, step int) (CommandResult, error) {
		if node.TimeoutMS != 1234 || step != 1 {
			t.Errorf("command callback got timeout %d and step %d", node.TimeoutMS, step)
		}
		if _, ok := ctx.Deadline(); ok {
			t.Error("graph layer applied timeout before command adapter launch")
		}
		return want, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "failed" || result.Checkpoint != nil {
		t.Fatalf("stop policy result = status %q, checkpoint bytes %d", result.Status, len(result.Checkpoint))
	}
	if commandInput.TestResult == nil || *commandInput.TestResult != want || commandInput.Prompt != "Review the command result." || commandInput.Step != 1 || commandInput.StepID != "step-1" || len(commandInput.Plan) != 2 || commandInput.Plan[0].ID != "step-1" {
		t.Fatalf("agent did not receive exact command result: %+v", commandInput)
	}
	if got, expected := eventTypes(result.Events), []string{"plan", "split", "command"}; !reflect.DeepEqual(got, expected) {
		t.Fatalf("stop event order = %v, want %v", got, expected)
	}
	if countEventType(result.Events, "step_completed") != 0 || countEventType(result.Events, "finished") != 0 {
		t.Fatalf("stop policy emitted success events: %v", eventTypes(result.Events))
	}
	commandEvent, ok := eventForNode(result.Events, "command", "test")
	if !ok {
		t.Fatal("command event missing")
	}
	var commandData struct {
		Result        CommandResult `json:"result"`
		Prompt        string        `json:"prompt"`
		AgentResponse string        `json:"agent_response"`
	}
	if err := json.Unmarshal(commandEvent.Data, &commandData); err != nil {
		t.Fatal(err)
	}
	if commandData.Result != want || commandData.Prompt != "Review the command result." || commandData.AgentResponse != "checked" {
		t.Fatalf("command event data = %+v", commandData)
	}

	continueDefinition := testDefinition(
		Node{ID: "test", Kind: KindCommand, Prompt: "Review the command result.", Argv: []string{"sh", "-c", "exit 7"}, OnFailure: "continue"},
		Node{ID: "review", Kind: KindAgent, Prompt: "Review the next phase."},
	)
	parsedContinue, err := Parse(mustJSON(t, continueDefinition))
	if err != nil {
		t.Fatal(err)
	}
	continueGraph, err := Compile(context.Background(), parsedContinue)
	if err != nil {
		t.Fatal(err)
	}
	continueAgent := func(_ context.Context, input AgentInput) (string, error) {
		if input.Kind == KindSplit {
			return input.StepTitle, nil
		}
		return "continued", nil
	}
	continueCommand := func(context.Context, Node, int) (CommandResult, error) { return want, nil }
	first, err := continueGraph.Run(context.Background(), nil, nil, continueAgent, continueCommand)
	if err != nil || first.Status != "paused" || len(first.Checkpoint) == 0 {
		t.Fatalf("continue policy did not pause after the failed command: result=%+v err=%v", first, err)
	}
	if got, expected := eventTypes(first.Events), []string{"plan", "split", "command", "phase", "step_completed"}; !reflect.DeepEqual(got, expected) {
		t.Fatalf("continue event order = %v, want %v", got, expected)
	}
	second, err := continueGraph.Run(context.Background(), first.Checkpoint, nil, continueAgent, continueCommand)
	if err != nil || second.Status != "completed" {
		t.Fatalf("continue policy final step = %+v, err %v", second, err)
	}
	if countEventType(second.Events, "step_completed") != 1 || countEventType(second.Events, "finished") != 1 {
		t.Fatalf("continued final step lacks completion events: %v", eventTypes(second.Events))
	}
}

func TestCallbackErrorsKeepCauseAndPartialEvents(t *testing.T) {
	pending := errors.New("action result pending")
	definition, err := Parse(mustJSON(t, testDefinition(
		Node{ID: "test", Kind: KindCommand, Prompt: "Review the command result.", Argv: []string{"tool", "arg"}, OnFailure: "continue"},
	)))
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Compile(context.Background(), definition)
	if err != nil {
		t.Fatal(err)
	}
	result, runErr := graph.Run(context.Background(), nil, nil, func(_ context.Context, input AgentInput) (string, error) {
		if input.Kind == KindSplit {
			return input.StepTitle, nil
		}
		return "fixed", nil
	}, func(context.Context, Node, int) (CommandResult, error) {
		return CommandResult{ExitCode: -1}, pending
	})
	if !errors.Is(runErr, pending) {
		t.Fatalf("callback cause not preserved: %v", runErr)
	}
	if result.Status != "failed" || result.Checkpoint != nil {
		t.Fatalf("callback error result = %+v", result)
	}
	if got, expected := eventTypes(result.Events), []string{"plan", "split", "command"}; !reflect.DeepEqual(got, expected) {
		t.Fatalf("partial event order = %v, want %v", got, expected)
	}
	commandEvent, ok := eventForNode(result.Events, "command", "test")
	if !ok || !containsJSON(commandEvent.Data, `"error":"action result pending"`) {
		t.Fatalf("pending command event missing its result error: %+v", commandEvent)
	}
}

func TestConcurrentRunsUseSeparatePerCallState(t *testing.T) {
	definition, err := Parse(mustJSON(t, testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review."})))
	if err != nil {
		t.Fatal(err)
	}
	definition.Steps = []string{"only"}
	definition, err = normalize(definition)
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Compile(context.Background(), definition)
	if err != nil {
		t.Fatal(err)
	}
	type runOutput struct {
		name   string
		result Result
		err    error
	}
	outputs := make(chan runOutput, 2)
	var wait sync.WaitGroup
	for _, name := range []string{"alpha", "beta"} {
		name := name
		wait.Add(1)
		go func() {
			defer wait.Done()
			result, err := graph.Run(context.Background(), nil, []string{name}, func(_ context.Context, input AgentInput) (string, error) {
				for _, message := range input.Messages {
					if name == "alpha" && strings.Contains(message, "beta") || name == "beta" && strings.Contains(message, "alpha") {
						return "", fmt.Errorf("run %s saw another session's message %q", name, message)
					}
				}
				if input.Kind == KindSplit {
					return name + " split", nil
				}
				return name + " phase", nil
			}, nil)
			outputs <- runOutput{name: name, result: result, err: err}
		}()
	}
	wait.Wait()
	close(outputs)
	for output := range outputs {
		if output.err != nil || output.result.Status != "completed" {
			t.Fatalf("concurrent run %s = %+v, err %v", output.name, output.result, output.err)
		}
		if !hasEventData(output.result.Events, output.name) {
			t.Fatalf("concurrent result for %s contains no isolated user content: %+v", output.name, output.result.Events)
		}
	}
}

func eventTypes(events []Event) []string {
	result := make([]string, len(events))
	for i, event := range events {
		result[i] = event.Type
	}
	return result
}

func countEventType(events []Event, eventType string) int {
	count := 0
	for _, event := range events {
		if event.Type == eventType {
			count++
		}
	}
	return count
}

func eventForNode(events []Event, eventType, nodeID string) (Event, bool) {
	for _, event := range events {
		if event.Type == eventType && event.NodeID == nodeID {
			return event, true
		}
	}
	return Event{}, false
}

func eventPrompt(t *testing.T, event Event) string {
	t.Helper()
	var data struct {
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal(event.Data, &data); err != nil {
		t.Fatal(err)
	}
	return data.Prompt
}

func containsJSON(data []byte, text string) bool {
	return strings.Contains(string(data), text)
}

func hasEventData(events []Event, text string) bool {
	for _, event := range events {
		if containsJSON(event.Data, text) {
			return true
		}
	}
	return false
}

func TestCommandTimeoutIsPassedToExecutor(t *testing.T) {
	definition, err := Parse(mustJSON(t, testDefinition(Node{
		ID: "test", Kind: KindCommand, Prompt: "Review command.", Argv: []string{"true"}, TimeoutMS: 25,
	})))
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Compile(context.Background(), definition)
	if err != nil {
		t.Fatal(err)
	}
	var gotTimeout int
	_, runErr := graph.Run(context.Background(), nil, nil, FixedAgent, func(ctx context.Context, node Node, _ int) (CommandResult, error) {
		gotTimeout = node.TimeoutMS
		if _, hasDeadline := ctx.Deadline(); hasDeadline {
			t.Error("graph layer should not consume command timeout before executor launch")
		}
		return CommandResult{}, nil
	})
	if runErr != nil {
		t.Fatal(runErr)
	}
	if gotTimeout != 25 {
		t.Fatalf("executor did not receive configured timeout: %d", gotTimeout)
	}
}
