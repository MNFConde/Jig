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

func TestInspectContextAndCompressedResumePreserveAgentHistory(t *testing.T) {
	definition, err := Parse(mustJSON(t, testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review."})))
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Compile(context.Background(), definition)
	if err != nil {
		t.Fatal(err)
	}
	var calls []AgentInput
	agent := func(_ context.Context, input AgentInput) (string, error) {
		calls = append(calls, input)
		if input.Kind == KindSplit {
			return input.StepTitle, nil
		}
		return "response from " + input.NodeID, nil
	}

	first, err := graph.RunWithPlanContext(context.Background(), nil, []string{"same text", "same text"}, []int64{2, 5}, nil, agent, nil, nil, "", "", nil)
	if err != nil || first.Status != "paused" || len(first.Checkpoint) == 0 {
		t.Fatalf("first invocation = %+v, err %v", first, err)
	}
	callCount := len(calls)
	inspected, err := graph.InspectContext(context.Background(), first.Checkpoint, []string{"same text", "same text"}, []int64{2, 5}, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != callCount {
		t.Fatalf("context inspection invoked workflow nodes: calls before=%d after=%d", callCount, len(calls))
	}
	userSources := make([]int64, 0, 2)
	for _, message := range inspected {
		if message.Kind == ContextUser {
			userSources = append(userSources, message.SourceSeq)
		}
	}
	if !reflect.DeepEqual(userSources, []int64{2, 5}) {
		t.Fatalf("inspected user provenance = %v, want exact duplicate-text identities [2 5]; context=%+v", userSources, inspected)
	}

	compressed, sources, err := CompressContext(inspected, "summary-1", "combined user request")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sources, []int64{2, 5}) {
		t.Fatalf("compressed source mapping = %v, want [2 5]", sources)
	}
	var resumedInput AgentInput
	resumedAgent := func(_ context.Context, input AgentInput) (string, error) {
		calls = append(calls, input)
		if input.Kind == KindSplit {
			return input.StepTitle, nil
		}
		if input.NodeID == "review" && input.Step == 2 {
			resumedInput = input
		}
		return "response from " + input.NodeID, nil
	}
	resumed, err := graph.RunWithPlanContext(context.Background(), first.Checkpoint, []string{"same text", "same text", "new request"}, []int64{2, 5, 8}, compressed, resumedAgent, nil, nil, "", "", nil)
	if err != nil || resumed.Status != "completed" {
		t.Fatalf("compressed resume = %+v, err %v", resumed, err)
	}
	if len(resumedInput.Messages) == 0 || resumedInput.Messages[0] != "combined user request" {
		t.Fatalf("resumed model context does not begin with summary: %q", resumedInput.Messages)
	}
	for _, message := range resumedInput.Messages {
		if message == "same text" {
			t.Fatalf("compressed user text was sent again to the model: %q", resumedInput.Messages)
		}
	}
	if !containsString(resumedInput.Messages, "new request") || !containsString(resumedInput.Messages, "response from review") {
		t.Fatalf("resume lost the post-compression user message or prior agent output: %q", resumedInput.Messages)
	}
	for _, input := range calls[callCount:] {
		if input.Kind == KindPlan || input.Kind == KindSplit {
			t.Fatalf("resume re-ran planning after a checkpoint: %+v", input)
		}
	}
}

func TestInspectContextRejectsMissingAndIncompatibleCheckpoints(t *testing.T) {
	definition, err := Parse(mustJSON(t, testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review."})))
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Compile(context.Background(), definition)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := graph.InspectContext(context.Background(), nil, nil, nil, nil, "", ""); err == nil {
		t.Fatal("InspectContext accepted missing checkpoint bytes")
	}
	first, err := graph.Run(context.Background(), nil, []string{"input"}, FixedAgent, nil)
	if err != nil || first.Status != "paused" {
		t.Fatalf("checkpoint setup = %+v, err %v", first, err)
	}

	changed := definition
	changed.Nodes = append([]Node(nil), definition.Nodes...)
	for i := range changed.Nodes {
		if changed.Nodes[i].ID == "review" {
			changed.Nodes[i].Prompt = "Different prompt."
		}
	}
	changed, err = normalize(changed)
	if err != nil {
		t.Fatal(err)
	}
	otherGraph, err := Compile(context.Background(), changed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := otherGraph.InspectContext(context.Background(), first.Checkpoint, []string{"input"}, []int64{3}, nil, "", ""); !errors.Is(err, ErrIncompatibleCheckpoint) {
		t.Fatalf("InspectContext error = %v, want ErrIncompatibleCheckpoint", err)
	}
}

func TestResumeRejectsChangedOrTruncatedUserHistory(t *testing.T) {
	definition, err := Parse(mustJSON(t, testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review."})))
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Compile(context.Background(), definition)
	if err != nil {
		t.Fatal(err)
	}
	first, err := graph.Run(context.Background(), nil, []string{"first", "second"}, FixedAgent, nil)
	if err != nil || first.Status != "paused" {
		t.Fatalf("checkpoint setup = %+v, err %v", first, err)
	}
	for _, test := range []struct {
		name     string
		messages []string
	}{
		{name: "truncated history", messages: []string{"first"}},
		{name: "changed prior message", messages: []string{"first", "edited", "new"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var nodeCalls int
			result, err := graph.Run(context.Background(), first.Checkpoint, test.messages, func(context.Context, AgentInput) (string, error) {
				nodeCalls++
				return "unexpected", nil
			}, nil)
			if err == nil || result.Status != "failed" || nodeCalls != 0 {
				t.Fatalf("invalid history resumed workflow: result=%+v err=%v agent calls=%d", result, err, nodeCalls)
			}
		})
	}
}

func TestAgentCallbackFailureIsObservableAndRetryable(t *testing.T) {
	definition, err := Parse(mustJSON(t, testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review."})))
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Compile(context.Background(), definition)
	if err != nil {
		t.Fatal(err)
	}
	callbackErr := errors.New("review agent unavailable")
	failed, err := graph.Run(context.Background(), nil, []string{"task"}, func(_ context.Context, input AgentInput) (string, error) {
		if input.NodeID == "review" {
			return "", callbackErr
		}
		if input.Kind == KindSplit {
			return input.StepTitle, nil
		}
		return "planned", nil
	}, nil)
	if !errors.Is(err, callbackErr) || failed.Status != "failed" || failed.Checkpoint != nil {
		t.Fatalf("agent failure = %+v, err %v", failed, err)
	}
	if got, want := eventTypes(failed.Events), []string{"plan", "split", "callback_failed"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("failure event order = %v, want %v", got, want)
	}

	retried, err := graph.Run(context.Background(), nil, []string{"task"}, FixedAgent, nil)
	if err != nil || retried.Status != "paused" || len(retried.Checkpoint) == 0 {
		t.Fatalf("retry from the last committed state = %+v, err %v", retried, err)
	}
}

func TestGeneratedPlanPersistenceFailureStopsBeforePhaseExecution(t *testing.T) {
	definition := testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review."})
	definition.SchemaVersion, definition.Steps = GeneratedPlanSchemaVersion, nil
	definition, err := normalize(definition)
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Compile(context.Background(), definition)
	if err != nil {
		t.Fatal(err)
	}
	persistErr := errors.New("plan store unavailable")
	var persistCalls, phaseCalls int
	result, err := graph.RunWithPlan(context.Background(), nil, []string{"task"}, func(_ context.Context, input AgentInput) (string, error) {
		if input.NodeID == "split" {
			return `{"steps":[{"id":"inspect","title":"Inspect"}]}`, nil
		}
		if input.NodeID == "review" {
			phaseCalls++
		}
		return "response", nil
	}, nil, nil, "", "", func(context.Context, []PlanStep, string, string) error {
		persistCalls++
		return persistErr
	})
	if !errors.Is(err, persistErr) || result.Status != "failed" || result.Checkpoint != nil {
		t.Fatalf("plan persistence failure = %+v, err %v", result, err)
	}
	if persistCalls != 1 || phaseCalls != 0 {
		t.Fatalf("persistence calls=%d phase calls=%d; failed plan persistence must precede phase work", persistCalls, phaseCalls)
	}
	if got, want := eventTypes(result.Events), []string{"plan"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("events after persistence failure = %v, want %v", got, want)
	}
}

func TestGeneratedPlanFailureRecoversFromPersistedPlan(t *testing.T) {
	definition := testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review."})
	definition.SchemaVersion, definition.Steps = GeneratedPlanSchemaVersion, nil
	definition, err := normalize(definition)
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Compile(context.Background(), definition)
	if err != nil {
		t.Fatal(err)
	}
	phaseErr := errors.New("review callback failed")
	var savedPlan []PlanStep
	var savedPlanResponse, savedPlanContext string
	persistCalls := 0
	persist := func(_ context.Context, plan []PlanStep, response, planContext string) error {
		persistCalls++
		savedPlan = clonePlan(plan)
		savedPlanResponse, savedPlanContext = response, planContext
		return nil
	}
	first, err := graph.RunWithPlan(context.Background(), nil, []string{"task"}, func(_ context.Context, input AgentInput) (string, error) {
		switch input.Kind {
		case KindSplit:
			return `{"steps":[{"id":"inspect","title":"Inspect"},{"id":"verify","title":"Verify"}]}`, nil
		case KindAgent:
			return "", phaseErr
		default:
			return "saved planning response", nil
		}
	}, nil, nil, "", "", persist)
	if !errors.Is(err, phaseErr) || first.Status != "failed" || first.Checkpoint != nil {
		t.Fatalf("first generated-plan attempt = %+v, err %v", first, err)
	}
	if persistCalls != 1 || len(savedPlan) != 2 || savedPlanResponse == "" || savedPlanContext != "saved planning response" {
		t.Fatalf("persisted plan state = plan=%+v response=%q context=%q calls=%d", savedPlan, savedPlanResponse, savedPlanContext, persistCalls)
	}

	var retryKinds []string
	retryAgent := func(_ context.Context, input AgentInput) (string, error) {
		retryKinds = append(retryKinds, input.Kind)
		return "reviewed " + input.StepID, nil
	}
	retried, err := graph.RunWithPlan(context.Background(), nil, []string{"task"}, retryAgent, nil, savedPlan, savedPlanResponse, savedPlanContext, persist)
	if err != nil || retried.Status != "paused" || len(retried.Checkpoint) == 0 {
		t.Fatalf("recovered first step = %+v, err %v", retried, err)
	}
	completed, err := graph.RunWithPlan(context.Background(), retried.Checkpoint, []string{"task"}, retryAgent, nil, savedPlan, savedPlanResponse, savedPlanContext, persist)
	if err != nil || completed.Status != "completed" {
		t.Fatalf("recovered final step = %+v, err %v", completed, err)
	}
	if persistCalls != 1 || !reflect.DeepEqual(retryKinds, []string{KindAgent, KindAgent}) {
		t.Fatalf("recovery repeated plan work: persist calls=%d retry agent kinds=%v", persistCalls, retryKinds)
	}
	if retried.Events[0].Type != "plan" || retried.Events[1].Type != "split" {
		t.Fatalf("recovered first step lacks plan context events: %+v", retried.Events)
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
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
