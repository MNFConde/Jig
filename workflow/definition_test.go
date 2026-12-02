package workflow

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseRejectsInvalidWorkflowDefinitions(t *testing.T) {
	base := testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review this step."})
	tests := []struct {
		name   string
		mutate func(Definition) Definition
		input  func([]byte) []byte
	}{
		{
			name: "unknown top-level field",
			input: func(data []byte) []byte {
				return bytesReplaceOnce(data, []byte(`"start":"plan"`), []byte(`"start":"plan","extra":true`))
			},
		},
		{
			name: "unknown node field",
			input: func(data []byte) []byte {
				return bytesReplaceOnce(data, []byte(`"id":"review","kind":"agent"`), []byte(`"id":"review","kind":"agent","extra":true`))
			},
		},
		{
			name: "duplicate node ID",
			mutate: func(d Definition) Definition {
				d.Nodes[1].ID = d.Nodes[0].ID
				return d
			},
		},
		{
			name:   "unknown edge target",
			mutate: func(d Definition) Definition { d.Edges[0].To = "missing"; return d },
		},
		{
			name: "cycle outside step loop",
			mutate: func(d Definition) Definition {
				d.Edges = append(d.Edges, Edge{From: "review", To: "plan", When: WhenNext})
				return d
			},
		},
		{
			name: "unreachable node",
			mutate: func(d Definition) Definition {
				d.Nodes = append(d.Nodes, Node{ID: "orphan", Kind: KindAgent, Prompt: "Unreachable."})
				d.Edges = append(d.Edges, Edge{From: "orphan", To: "step_end", When: WhenNext})
				return d
			},
		},
		{
			name:   "empty prompt",
			mutate: func(d Definition) Definition { d.Nodes[2].Prompt = "  \n"; return d },
		},
		{
			name:   "missing steps",
			mutate: func(d Definition) Definition { d.Steps = nil; return d },
		},
		{
			name:   "bad step end condition",
			mutate: func(d Definition) Definition { d.Edges[len(d.Edges)-2].When = "other"; return d },
		},
		{
			name: "more steps skips first phase",
			mutate: func(d Definition) Definition {
				d.Nodes = append(d.Nodes, Node{ID: "audit", Kind: KindAgent, Prompt: "Audit."})
				d.Edges = []Edge{
					{From: "plan", To: "split", When: WhenNext},
					{From: "split", To: "review", When: WhenNext},
					{From: "review", To: "audit", When: WhenNext},
					{From: "audit", To: "step_end", When: WhenNext},
					{From: "step_end", To: "audit", When: WhenMoreSteps},
					{From: "step_end", To: "finish", When: WhenDone},
				}
				return d
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data, err := json.Marshal(base)
			if err != nil {
				t.Fatal(err)
			}
			if test.mutate != nil {
				data, err = json.Marshal(test.mutate(base))
				if err != nil {
					t.Fatal(err)
				}
			}
			if test.input != nil {
				data = test.input(data)
			}
			if _, err := Parse(data); err == nil {
				t.Fatalf("Parse(%s) unexpectedly succeeded", data)
			}
		})
	}
}

func TestParseValidatesCommandArgumentsAndDefaults(t *testing.T) {
	command := Node{ID: "test", Kind: KindCommand, Prompt: "Review test output.", Argv: []string{"sh", "-c", "exit 7"}}
	definition, err := Parse(mustJSON(t, testDefinition(command)))
	if err != nil {
		t.Fatal(err)
	}
	got := nodeByID(t, definition, "test")
	if got.TimeoutMS != DefaultTimeoutMS || got.OnFailure != "stop" {
		t.Fatalf("command defaults = timeout %d, failure %q", got.TimeoutMS, got.OnFailure)
	}

	for _, mutate := range []func(*Node){
		func(node *Node) { node.Argv = nil },
		func(node *Node) { node.Argv = []string{" "} },
		func(node *Node) { node.TimeoutMS = MaximumTimeoutMS + 1 },
		func(node *Node) { node.TimeoutMS = -1 },
		func(node *Node) { node.OnFailure = "retry" },
	} {
		invalid := testDefinition(command)
		mutate(&invalid.Nodes[2])
		if _, err := Parse(mustJSON(t, invalid)); err == nil {
			t.Fatalf("invalid command node unexpectedly parsed: %+v", invalid.Nodes[2])
		}
	}
	invalidNonCommand := testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review."})
	invalidNonCommand.Nodes[2].TimeoutMS = 100
	if _, err := Parse(mustJSON(t, invalidNonCommand)); err == nil {
		t.Fatal("non-command timeout_ms unexpectedly parsed")
	}
}

func TestParseRejectsModelCredentialsInEndpoint(t *testing.T) {
	definition := testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review."})
	definition.SchemaVersion = GeneratedPlanSchemaVersion
	definition.Steps = nil
	definition.Model = &ModelConfig{Model: "local-model", BaseURL: "http://127.0.0.1:18127/v1", APIKeyEnv: "JIG_MODEL_KEY"}
	if _, err := Parse(mustJSON(t, definition)); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"file:///tmp/model", "/v1", "https://user:secret@example.com/v1", "https://example.com/v1?key=secret"} {
		definition.Model.BaseURL = endpoint
		_, err := Parse(mustJSON(t, definition))
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("model endpoint should be rejected without echoing credentials: %v", err)
		}
	}
}

func TestParseVersionUsesNormalizedContent(t *testing.T) {
	definition := testDefinition(Node{ID: "review", Kind: KindAgent, Prompt: "Review."}, Node{ID: "audit", Kind: KindAgent, Prompt: "Audit."})
	first, err := Parse(mustJSON(t, definition))
	if err != nil {
		t.Fatal(err)
	}
	for left, right := 0, len(definition.Nodes)-1; left < right; left, right = left+1, right-1 {
		definition.Nodes[left], definition.Nodes[right] = definition.Nodes[right], definition.Nodes[left]
	}
	for left, right := 0, len(definition.Edges)-1; left < right; left, right = left+1, right-1 {
		definition.Edges[left], definition.Edges[right] = definition.Edges[right], definition.Edges[left]
	}
	second, err := Parse(mustJSON(t, definition))
	if err != nil {
		t.Fatal(err)
	}
	if first.Version == "" || first.Version != second.Version {
		t.Fatalf("normalized versions differ: %q != %q", first.Version, second.Version)
	}
}

func testDefinition(stages ...Node) Definition {
	definition := Definition{
		SchemaVersion: SchemaVersion,
		Start:         "plan",
		Steps:         []string{"first", "second"},
		Nodes: []Node{
			{ID: "plan", Kind: KindPlan, Prompt: "Plan the task."},
			{ID: "split", Kind: KindSplit, Prompt: "Split the task."},
		},
	}
	definition.Nodes = append(definition.Nodes, stages...)
	definition.Nodes = append(definition.Nodes,
		Node{ID: "step_end", Kind: KindStepEnd},
		Node{ID: "finish", Kind: KindFinish},
	)
	first := "step_end"
	if len(stages) > 0 {
		first = stages[0].ID
	}
	definition.Edges = append(definition.Edges,
		Edge{From: "plan", To: "split", When: WhenNext},
		Edge{From: "split", To: first, When: WhenNext},
	)
	for i, stage := range stages {
		next := "step_end"
		if i+1 < len(stages) {
			next = stages[i+1].ID
		}
		definition.Edges = append(definition.Edges, Edge{From: stage.ID, To: next, When: WhenNext})
	}
	definition.Edges = append(definition.Edges,
		Edge{From: "step_end", To: first, When: WhenMoreSteps},
		Edge{From: "step_end", To: "finish", When: WhenDone},
	)
	return definition
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func nodeByID(t *testing.T, definition Definition, id string) Node {
	t.Helper()
	for _, node := range definition.Nodes {
		if node.ID == id {
			return node
		}
	}
	t.Fatalf("node %q not found", id)
	return Node{}
}

func bytesReplaceOnce(data, old, replacement []byte) []byte {
	return []byte(strings.Replace(string(data), string(old), string(replacement), 1))
}
