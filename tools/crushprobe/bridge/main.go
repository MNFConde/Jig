package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"jig/core"
	"jig/session"
	"jig/workflow"
)

const (
	stateDirName   = ".jig"
	databaseName   = "crushprobe.sqlite"
	workflowName   = "crushprobe-workflow.json"
	sessionFile    = "crushprobe-session"
	initialRequest = "Implement Add(a, b int) int in add.go, then verify and summarize without editing."
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: bridge start|resume")
	}
	workDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get project directory: %w", err)
	}
	workDir, err = filepath.EvalSymlinks(workDir)
	if err != nil {
		return fmt.Errorf("resolve project directory: %w", err)
	}
	stateDir := filepath.Join(workDir, stateDirName)
	dbPath := filepath.Join(stateDir, databaseName)

	switch args[0] {
	case "pending":
		return checkPending(ctx, stateDir, dbPath)
	case "start":
		return start(ctx, workDir, stateDir, dbPath)
	case "resume":
		return resume(ctx, stateDir, dbPath)
	default:
		return errors.New("usage: bridge start|resume")
	}
}

func start(ctx context.Context, workDir, stateDir, dbPath string) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return fmt.Errorf("create probe state directory: %w", err)
	}
	sessionPath := filepath.Join(stateDir, sessionFile)
	if _, err := os.Stat(sessionPath); err == nil {
		return fmt.Errorf("probe session already exists in %s; use a fresh temporary project", workDir)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("check probe session: %w", err)
	}

	definition, err := json.MarshalIndent(probeWorkflow(), "", "  ")
	if err != nil {
		return fmt.Errorf("encode workflow: %w", err)
	}
	workflowPath := filepath.Join(stateDir, workflowName)
	if err := writeExclusive(workflowPath, definition, 0o600); err != nil {
		return fmt.Errorf("persist workflow config: %w", err)
	}

	service, err := core.OpenWithExternalAgent(ctx, dbPath, crushAgent(""))
	if err != nil {
		return fmt.Errorf("open core to publish workflow: %w", err)
	}
	publication, publishErr := service.PublishWorkflow(ctx, definition)
	closeErr := service.Close()
	if publishErr != nil {
		return fmt.Errorf("publish workflow: %w", publishErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close publisher: %w", closeErr)
	}

	service, err = core.OpenWithExternalAgent(ctx, dbPath, crushAgent(""))
	if err != nil {
		return fmt.Errorf("open core to create session: %w", err)
	}
	created, createErr := service.Create(ctx, workDir)
	closeErr = service.Close()
	if createErr != nil {
		return fmt.Errorf("create workflow session: %w", createErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close creator: %w", closeErr)
	}
	if err := writeExclusive(sessionPath, []byte(created.ID+"\n"), 0o600); err != nil {
		return fmt.Errorf("persist session ID: %w", err)
	}

	// Reopen after the ID exists so all model calls can be associated with it.
	service, err = core.OpenWithExternalAgent(ctx, dbPath, crushAgent(created.ID))
	if err != nil {
		return fmt.Errorf("reopen core with session-bound agent: %w", err)
	}
	message, appendErr := service.Append(ctx, created.ID, 0, initialRequest)
	if appendErr != nil {
		_ = service.Close()
		return fmt.Errorf("append initial task: %w", appendErr)
	}
	state, advanceErr := service.Advance(ctx, created.ID, message.Revision)
	closeErr = service.Close()
	if advanceErr != nil {
		return fmt.Errorf("advance first step: %w (status %s, revision %d)", advanceErr, state.Status, state.Revision)
	}
	if closeErr != nil {
		return fmt.Errorf("close first-step service: %w", closeErr)
	}
	if state.Status != "paused" {
		return fmt.Errorf("first advance returned status %q, want paused", state.Status)
	}
	events, err := readEvents(ctx, dbPath, created.ID)
	if err != nil {
		return err
	}
	if err := requirePlan(events); err != nil {
		return err
	}
	return printEvidence("start", publication.Version, state, events)
}

func resume(ctx context.Context, stateDir, dbPath string) error {
	sessionID, err := os.ReadFile(filepath.Join(stateDir, sessionFile))
	if err != nil {
		return fmt.Errorf("read session ID (run start in this temporary project first): %w", err)
	}
	id := stringTrimSpace(sessionID)
	if id == "" {
		return errors.New("saved session ID is empty")
	}
	service, err := core.OpenWithExternalAgent(ctx, dbPath, crushAgent(id))
	if err != nil {
		return fmt.Errorf("open core with session-bound agent: %w", err)
	}
	current, err := service.Status(ctx, id)
	if err != nil {
		_ = service.Close()
		return fmt.Errorf("read session status: %w", err)
	}
	if current.Status != "paused" {
		_ = service.Close()
		return fmt.Errorf("resume requires paused session, got %q at revision %d", current.Status, current.Revision)
	}
	state, advanceErr := service.Advance(ctx, id, current.Revision)
	closeErr := service.Close()
	if advanceErr != nil {
		return fmt.Errorf("advance resumed step: %w (status %s, revision %d)", advanceErr, state.Status, state.Revision)
	}
	if closeErr != nil {
		return fmt.Errorf("close resumed service: %w", closeErr)
	}
	if state.Status != "completed" {
		return fmt.Errorf("resumed advance returned status %q, want completed", state.Status)
	}
	events, err := readEvents(ctx, dbPath, id)
	if err != nil {
		return err
	}
	if err := requirePlan(events); err != nil {
		return err
	}
	return printEvidence("resume", state.WorkflowVersion, state, events)
}

func probeWorkflow() workflow.Definition {
	return workflow.Definition{
		SchemaVersion: workflow.GeneratedPlanSchemaVersion,
		Start:         "plan",
		Nodes: []workflow.Node{
			{ID: "plan", Kind: workflow.KindPlan, Prompt: "Plan the requested two-step change and state its acceptance criteria."},
			{ID: "split", Kind: workflow.KindSplit, Prompt: "Return exactly two ordered steps as strict JSON: {\"steps\":[{\"id\":\"build\",\"title\":\"...\"},{\"id\":\"verify\",\"title\":\"...\"}]}. Step 1 implements Add. Step 2 verifies it without editing."},
			{ID: "implement", Kind: workflow.KindAgent, Prompt: "Implement the current planned step in the small Go project. Keep the change focused and inspect the existing tests."},
			{ID: "command", Kind: workflow.KindCommand, Prompt: "Run the Go test suite for this project and report the exact result.", Argv: []string{"go", "test", "./..."}, OnFailure: "stop", TimeoutMS: int((2 * time.Minute).Milliseconds())},
			{ID: "review", Kind: workflow.KindAgent, Prompt: "Review the current step's code diff and test result. Report concrete issues; do not modify files."},
			{ID: "summary", Kind: workflow.KindAgent, Prompt: "Summarize the current step's change, test result, and any remaining work in a few sentences."},
			{ID: "step_end", Kind: workflow.KindStepEnd},
			{ID: "finish", Kind: workflow.KindFinish},
		},
		Edges: []workflow.Edge{
			{From: "plan", To: "split", When: workflow.WhenNext},
			{From: "split", To: "implement", When: workflow.WhenNext},
			{From: "implement", To: "command", When: workflow.WhenNext},
			{From: "command", To: "review", When: workflow.WhenNext},
			{From: "review", To: "summary", When: workflow.WhenNext},
			{From: "summary", To: "step_end", When: workflow.WhenNext},
			{From: "step_end", To: "implement", When: workflow.WhenMoreSteps},
			{From: "step_end", To: "finish", When: workflow.WhenDone},
		},
	}
}

func readEvents(ctx context.Context, dbPath, id string) ([]session.Event, error) {
	service, err := core.OpenWithExternalAgent(ctx, dbPath, crushAgent(id))
	if err != nil {
		return nil, fmt.Errorf("open core to read evidence: %w", err)
	}
	_, events, err := service.ReadEvents(ctx, id, 0)
	closeErr := service.Close()
	if err != nil {
		return nil, fmt.Errorf("read session events: %w", err)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close evidence reader: %w", closeErr)
	}
	return events, nil
}

func requirePlan(events []session.Event) error {
	for _, event := range events {
		if event.Type != "split" || event.NodeID != "split" {
			continue
		}
		var data struct {
			Plan []workflow.PlanStep `json:"plan"`
		}
		if err := json.Unmarshal(event.Data, &data); err != nil {
			return fmt.Errorf("decode persisted split event: %w", err)
		}
		if len(data.Plan) != 2 || data.Plan[0].ID != "build" || data.Plan[1].ID != "verify" {
			return fmt.Errorf("split plan must persist IDs build and verify; got %+v", data.Plan)
		}
		return nil
	}
	return errors.New("no persisted split event found")
}

func printEvidence(action, version string, state session.Session, events []session.Event) error {
	type eventEvidence struct {
		Seq    int64  `json:"seq"`
		Type   string `json:"type"`
		NodeID string `json:"node_id,omitempty"`
		Step   int    `json:"step,omitempty"`
	}
	evidence := struct {
		Action          string          `json:"action"`
		SessionID       string          `json:"session_id"`
		Status          string          `json:"status"`
		Revision        int64           `json:"revision"`
		WorkflowVersion string          `json:"workflow_version"`
		Events          []eventEvidence `json:"events"`
	}{Action: action, SessionID: state.ID, Status: state.Status, Revision: state.Revision, WorkflowVersion: version}
	for _, event := range events {
		evidence.Events = append(evidence.Events, eventEvidence{Seq: event.Seq, Type: event.Type, NodeID: event.NodeID, Step: event.Step})
	}
	return json.NewEncoder(os.Stdout).Encode(evidence)
}

func writeExclusive(path string, data []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return nil
}

func stringTrimSpace(value []byte) string {
	return string(bytesTrimSpace(value))
}

func bytesTrimSpace(value []byte) []byte {
	start, end := 0, len(value)
	for start < end && (value[start] == ' ' || value[start] == '\n' || value[start] == '\r' || value[start] == '\t') {
		start++
	}
	for end > start && (value[end-1] == ' ' || value[end-1] == '\n' || value[end-1] == '\r' || value[end-1] == '\t') {
		end--
	}
	return value[start:end]
}
