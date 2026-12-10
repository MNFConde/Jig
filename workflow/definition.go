package workflow

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
)

const (
	SchemaVersion              = 1
	GeneratedPlanSchemaVersion = 2
	DefaultTimeoutMS           = 30_000
	MaximumTimeoutMS           = 600_000

	KindPlan    = "plan"
	KindSplit   = "split"
	KindAgent   = "agent"
	KindCommand = "command"
	KindStepEnd = "step_end"
	KindFinish  = "finish"

	WhenNext      = "next"
	WhenMoreSteps = "more_steps"
	WhenDone      = "done"
)

// Definition is the normalized, executable form of one workflow JSON file.
// Version is derived from canonical normalized JSON and is never read from JSON.
type Definition struct {
	SchemaVersion int          `json:"schema_version"`
	Start         string       `json:"start"`
	Steps         []string     `json:"steps"`
	Model         *ModelConfig `json:"model,omitempty"`
	Simulation    string       `json:"simulation,omitempty"`
	Nodes         []Node       `json:"nodes"`
	Edges         []Edge       `json:"edges"`
	Version       string       `json:"-"`
}

// ModelConfig selects an optional model adapter for generated-plan workflows.
type ModelConfig struct {
	Model     string `json:"model"`
	BaseURL   string `json:"base_url"`
	TimeoutMS int    `json:"timeout_ms,omitempty"`
	APIKeyEnv string `json:"api_key_env,omitempty"`
}

// Node defines one configured workflow stage.
type Node struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Prompt    string   `json:"prompt,omitempty"`
	Argv      []string `json:"argv,omitempty"`
	OnFailure string   `json:"on_failure,omitempty"`
	TimeoutMS int      `json:"timeout_ms,omitempty"`
}

// Edge defines either a linear next edge or one of step_end's two decisions.
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
	When string `json:"when"`
}

// Parse decodes strict JSON and returns a validated, normalized definition.
func Parse(input []byte) (Definition, error) {
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.DisallowUnknownFields()
	var definition Definition
	if err := decoder.Decode(&definition); err != nil {
		return Definition{}, fmt.Errorf("decode workflow JSON: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return Definition{}, errors.New("decode workflow JSON: multiple top-level values")
		}
		return Definition{}, fmt.Errorf("decode trailing workflow JSON: %w", err)
	}
	return normalize(definition)
}

func normalize(definition Definition) (Definition, error) {
	definition.Version = ""
	if definition.SchemaVersion != SchemaVersion && definition.SchemaVersion != GeneratedPlanSchemaVersion {
		return Definition{}, fmt.Errorf("schema_version must be %d or %d", SchemaVersion, GeneratedPlanSchemaVersion)
	}
	if !validID(definition.Start) {
		return Definition{}, errors.New("start must be a valid node ID")
	}
	if definition.SchemaVersion == SchemaVersion {
		if len(definition.Steps) == 0 {
			return Definition{}, errors.New("steps must contain at least one non-empty title")
		}
		for i, title := range definition.Steps {
			definition.Steps[i] = strings.TrimSpace(title)
			if definition.Steps[i] == "" {
				return Definition{}, fmt.Errorf("steps[%d] must be non-empty", i)
			}
			if strings.IndexByte(title, 0) >= 0 {
				return Definition{}, fmt.Errorf("steps[%d] contains a NUL byte", i)
			}
		}
	} else if definition.Steps != nil {
		return Definition{}, errors.New("schema_version 2 must omit steps")
	}
	if definition.SchemaVersion != GeneratedPlanSchemaVersion && definition.Model != nil {
		return Definition{}, errors.New("schema_version 1 must omit model")
	}
	if definition.Simulation != "" && (definition.Simulation != "mock-v1" || definition.SchemaVersion != GeneratedPlanSchemaVersion || definition.Model != nil) {
		return Definition{}, errors.New("simulation must be mock-v1 on a v2 workflow without a model")
	}
	if definition.Model != nil {
		model := *definition.Model
		model.Model = strings.TrimSpace(model.Model)
		model.BaseURL = strings.TrimSpace(model.BaseURL)
		model.APIKeyEnv = strings.TrimSpace(model.APIKeyEnv)
		if model.Model == "" || strings.ContainsRune(model.Model, 0) {
			return Definition{}, errors.New("model.model must be a non-empty model identifier")
		}
		baseURL, err := url.Parse(model.BaseURL)
		if err != nil || baseURL.Hostname() == "" || (baseURL.Scheme != "http" && baseURL.Scheme != "https") ||
			baseURL.User != nil || baseURL.ForceQuery || baseURL.RawQuery != "" || baseURL.Fragment != "" {
			return Definition{}, errors.New("model.base_url must be an absolute HTTP(S) URL without user information, query, or fragment")
		}
		if strings.ContainsAny(model.APIKeyEnv, "=\x00") {
			return Definition{}, errors.New("model.api_key_env must name an environment variable")
		}
		if model.TimeoutMS < 0 || model.TimeoutMS > MaximumTimeoutMS {
			return Definition{}, fmt.Errorf("model.timeout_ms must be between 0 and %d", MaximumTimeoutMS)
		}
		definition.Model = &model
	}
	if len(definition.Nodes) == 0 {
		return Definition{}, errors.New("nodes must not be empty")
	}
	if len(definition.Edges) == 0 {
		return Definition{}, errors.New("edges must not be empty")
	}

	nodesByID := make(map[string]Node, len(definition.Nodes))
	kindCounts := map[string]int{}
	for i := range definition.Nodes {
		node := &definition.Nodes[i]
		if !validID(node.ID) {
			return Definition{}, fmt.Errorf("nodes[%d].id must be a valid node ID", i)
		}
		if _, exists := nodesByID[node.ID]; exists {
			return Definition{}, fmt.Errorf("duplicate node ID %q", node.ID)
		}
		if !validKind(node.Kind) {
			return Definition{}, fmt.Errorf("node %q has unknown kind %q", node.ID, node.Kind)
		}
		if strings.IndexByte(node.Prompt, 0) >= 0 {
			return Definition{}, fmt.Errorf("node %q prompt contains a NUL byte", node.ID)
		}
		if needsPrompt(node.Kind) && strings.TrimSpace(node.Prompt) == "" {
			return Definition{}, fmt.Errorf("node %q requires a non-empty prompt", node.ID)
		}
		if node.Kind == KindCommand {
			if definition.Simulation != "" {
				return Definition{}, errors.New("simulated workflows cannot contain command nodes")
			}
			if len(node.Argv) == 0 || strings.TrimSpace(node.Argv[0]) == "" {
				return Definition{}, fmt.Errorf("command node %q requires argv with a non-empty executable", node.ID)
			}
			for j, arg := range node.Argv {
				if strings.IndexByte(arg, 0) >= 0 {
					return Definition{}, fmt.Errorf("command node %q argv[%d] contains a NUL byte", node.ID, j)
				}
			}
			if node.TimeoutMS == 0 {
				node.TimeoutMS = DefaultTimeoutMS
			}
			if node.TimeoutMS < 1 || node.TimeoutMS > MaximumTimeoutMS {
				return Definition{}, fmt.Errorf("command node %q timeout_ms must be between 1 and %d", node.ID, MaximumTimeoutMS)
			}
			if node.OnFailure == "" {
				node.OnFailure = "stop"
			}
			if node.OnFailure != "stop" && node.OnFailure != "continue" {
				return Definition{}, fmt.Errorf("command node %q on_failure must be stop or continue", node.ID)
			}
		} else {
			if len(node.Argv) != 0 {
				return Definition{}, fmt.Errorf("non-command node %q cannot define argv", node.ID)
			}
			if node.TimeoutMS != 0 {
				return Definition{}, fmt.Errorf("non-command node %q cannot define timeout_ms", node.ID)
			}
			if node.OnFailure != "" {
				return Definition{}, fmt.Errorf("non-command node %q cannot define on_failure", node.ID)
			}
		}
		kindCounts[node.Kind]++
		nodesByID[node.ID] = *node
	}
	for _, required := range []string{KindPlan, KindSplit, KindStepEnd, KindFinish} {
		if kindCounts[required] != 1 {
			return Definition{}, fmt.Errorf("workflow must have exactly one %s node; got %d", required, kindCounts[required])
		}
	}
	startNode, exists := nodesByID[definition.Start]
	if !exists {
		return Definition{}, fmt.Errorf("start node %q does not exist", definition.Start)
	}
	if startNode.Kind != KindPlan {
		return Definition{}, fmt.Errorf("start node %q must have kind %q", definition.Start, KindPlan)
	}

	if err := validateEdges(definition, nodesByID); err != nil {
		return Definition{}, err
	}
	if err := validateReachability(definition); err != nil {
		return Definition{}, err
	}

	sort.Slice(definition.Nodes, func(i, j int) bool { return definition.Nodes[i].ID < definition.Nodes[j].ID })
	sort.Slice(definition.Edges, func(i, j int) bool {
		if definition.Edges[i].From != definition.Edges[j].From {
			return definition.Edges[i].From < definition.Edges[j].From
		}
		if definition.Edges[i].When != definition.Edges[j].When {
			return definition.Edges[i].When < definition.Edges[j].When
		}
		return definition.Edges[i].To < definition.Edges[j].To
	})
	canonical, err := json.Marshal(definition)
	if err != nil {
		return Definition{}, fmt.Errorf("canonicalize workflow: %w", err)
	}
	digest := sha256.Sum256(canonical)
	definition.Version = "sha256:" + hex.EncodeToString(digest[:])
	return definition, nil
}

func validateEdges(definition Definition, nodesByID map[string]Node) error {
	edgesFrom := make(map[string][]Edge, len(nodesByID))
	edgesSeen := make(map[string]struct{}, len(definition.Edges))
	for i, edge := range definition.Edges {
		if _, ok := nodesByID[edge.From]; !ok {
			return fmt.Errorf("edges[%d] has unknown from node %q", i, edge.From)
		}
		if _, ok := nodesByID[edge.To]; !ok {
			return fmt.Errorf("edges[%d] has unknown to node %q", i, edge.To)
		}
		if edge.From == edge.To {
			return fmt.Errorf("edges[%d] cannot be a self-edge", i)
		}
		key := edge.From + "\x00" + edge.When + "\x00" + edge.To
		if _, exists := edgesSeen[key]; exists {
			return fmt.Errorf("duplicate edge %q -> %q when %q", edge.From, edge.To, edge.When)
		}
		edgesSeen[key] = struct{}{}
		edgesFrom[edge.From] = append(edgesFrom[edge.From], edge)
	}

	for id, node := range nodesByID {
		outgoing := edgesFrom[id]
		switch node.Kind {
		case KindPlan, KindSplit, KindAgent, KindCommand:
			if len(outgoing) != 1 || outgoing[0].When != WhenNext {
				return fmt.Errorf("node %q must have exactly one next edge", id)
			}
		case KindStepEnd:
			if len(outgoing) != 2 {
				return fmt.Errorf("step_end node %q must have exactly two outgoing edges", id)
			}
			when := make(map[string]string, 2)
			for _, edge := range outgoing {
				if edge.When != WhenMoreSteps && edge.When != WhenDone {
					return fmt.Errorf("step_end node %q has invalid condition %q", id, edge.When)
				}
				if _, exists := when[edge.When]; exists {
					return fmt.Errorf("step_end node %q repeats condition %q", id, edge.When)
				}
				when[edge.When] = edge.To
			}
			if when[WhenMoreSteps] == "" || when[WhenDone] == "" {
				return fmt.Errorf("step_end node %q requires one more_steps and one done edge", id)
			}
		case KindFinish:
			if len(outgoing) != 0 {
				return fmt.Errorf("finish node %q cannot have outgoing edges", id)
			}
		}
	}

	planID, splitID, stepEndID, finishID := nodeIDOf(nodesByID, KindPlan), nodeIDOf(nodesByID, KindSplit), nodeIDOf(nodesByID, KindStepEnd), nodeIDOf(nodesByID, KindFinish)
	if definition.Start != planID {
		return fmt.Errorf("start %q must identify the plan node %q", definition.Start, planID)
	}
	if target := targetFor(edgesFrom[planID], WhenNext); target != splitID {
		return fmt.Errorf("plan node %q must lead to split node %q", planID, splitID)
	}
	firstPhase := targetFor(edgesFrom[splitID], WhenNext)
	if firstPhase == "" {
		return fmt.Errorf("split node %q has no next phase", splitID)
	}
	current := firstPhase
	seen := make(map[string]struct{}, len(nodesByID))
	for current != stepEndID {
		if _, exists := seen[current]; exists {
			return fmt.Errorf("workflow contains a cycle outside step_end.more_steps at node %q", current)
		}
		seen[current] = struct{}{}
		node, ok := nodesByID[current]
		if !ok {
			return fmt.Errorf("phase chain points to unknown node %q", current)
		}
		if node.Kind != KindAgent && node.Kind != KindCommand {
			return fmt.Errorf("phase chain from split reaches %s node %q before step_end", node.Kind, current)
		}
		current = targetFor(edgesFrom[current], WhenNext)
		if current == "" {
			return fmt.Errorf("phase node %q has no next edge", node.ID)
		}
	}
	if targetFor(edgesFrom[stepEndID], WhenMoreSteps) != firstPhase {
		return fmt.Errorf("step_end.more_steps must return to the first phase %q", firstPhase)
	}
	if targetFor(edgesFrom[stepEndID], WhenDone) != finishID {
		return fmt.Errorf("step_end.done must lead to finish node %q", finishID)
	}
	return nil
}

func validateReachability(definition Definition) error {
	outgoing := make(map[string][]string, len(definition.Nodes))
	for _, edge := range definition.Edges {
		outgoing[edge.From] = append(outgoing[edge.From], edge.To)
	}
	visited := make(map[string]struct{}, len(definition.Nodes))
	queue := []string{definition.Start}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if _, exists := visited[current]; exists {
			continue
		}
		visited[current] = struct{}{}
		queue = append(queue, outgoing[current]...)
	}
	if len(visited) != len(definition.Nodes) {
		var unreachable []string
		for _, node := range definition.Nodes {
			if _, exists := visited[node.ID]; !exists {
				unreachable = append(unreachable, node.ID)
			}
		}
		sort.Strings(unreachable)
		return fmt.Errorf("unreachable nodes: %s", strings.Join(unreachable, ", "))
	}
	return nil
}

func nodeIDOf(nodes map[string]Node, kind string) string {
	for id, node := range nodes {
		if node.Kind == kind {
			return id
		}
	}
	return ""
}

func targetFor(edges []Edge, when string) string {
	for _, edge := range edges {
		if edge.When == when {
			return edge.To
		}
	}
	return ""
}

func validID(id string) bool {
	if id == "" || strings.TrimSpace(id) != id || strings.HasPrefix(id, "__jig_") {
		return false
	}
	for _, r := range id {
		if !(r == '_' || r == '-' || r == '.' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func validKind(kind string) bool {
	switch kind {
	case KindPlan, KindSplit, KindAgent, KindCommand, KindStepEnd, KindFinish:
		return true
	default:
		return false
	}
}

func needsPrompt(kind string) bool {
	return kind == KindPlan || kind == KindSplit || kind == KindAgent || kind == KindCommand
}
