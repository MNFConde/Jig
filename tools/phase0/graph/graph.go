package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

type WorkflowSpec struct {
	Version    string `json:"version"`
	Prompt     string `json:"prompt"`
	GraphName  string `json:"graph_name"`
	PlanNode   string `json:"plan_node"`
	ActionNode string `json:"action_node"`
	VerifyNode string `json:"verify_node"`
	TotalSteps int    `json:"total_steps"`
}

type RunState struct {
	Version    string `json:"version"`
	Prompt     string `json:"prompt"`
	TotalSteps int    `json:"total_steps"`
	Step       int    `json:"step"`
	Completed  int    `json:"completed"`
	ActionDone bool   `json:"action_done"`
}

func init() {
	schema.RegisterName[RunState]("jig_phase0_graph_run_state_v1")
}

func defaultWorkflow() WorkflowSpec {
	return WorkflowSpec{
		Version:    "wf-v1",
		Prompt:     "Use the fixed offline plan.",
		GraphName:  "jig-plan-cycle",
		PlanNode:   "plan",
		ActionNode: "action",
		VerifyNode: "verify",
		TotalSteps: 2,
	}
}

func validateWorkflow(spec WorkflowSpec) error {
	if strings.TrimSpace(spec.Version) == "" {
		return errors.New("workflow version cannot be empty")
	}
	if strings.TrimSpace(spec.Prompt) == "" {
		return errors.New("workflow prompt cannot be empty")
	}
	if strings.TrimSpace(spec.GraphName) == "" {
		return errors.New("graph name cannot be empty")
	}
	if spec.TotalSteps < 1 || spec.TotalSteps > 100 {
		return errors.New("total steps must be between 1 and 100")
	}
	for label, node := range map[string]string{
		"plan": spec.PlanNode, "action": spec.ActionNode, "verify": spec.VerifyNode,
	} {
		if node == "" || node == compose.START || node == compose.END || strings.TrimSpace(node) != node {
			return fmt.Errorf("%s node has an invalid key %q", label, node)
		}
		for _, r := range node {
			if !(r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
				return fmt.Errorf("%s node key %q has unsupported character %q", label, node, r)
			}
		}
	}
	return nil
}

func compileWorkflow(ctx context.Context, db *sql.DB, sessionID string, spec WorkflowSpec, checkpointStore compose.CheckPointStore) (compose.Runnable[RunState, RunState], error) {
	if err := validateWorkflow(spec); err != nil {
		return nil, err
	}
	graph := compose.NewGraph[RunState, RunState]()
	plan := compose.InvokableLambda(func(ctx context.Context, state RunState) (RunState, error) {
		state.Step = state.Completed + 1
		state.ActionDone = false
		if err := recordEvent(ctx, db, sessionID, "plan_started", spec.PlanNode, state.Step, state.Prompt, state.Version); err != nil {
			return RunState{}, err
		}
		return state, nil
	})
	if err := graph.AddLambdaNode(spec.PlanNode, plan); err != nil {
		return nil, fmt.Errorf("add plan node %q: %w", spec.PlanNode, err)
	}
	action := compose.InvokableLambda(func(ctx context.Context, state RunState) (RunState, error) {
		if state.Step != state.Completed+1 || state.Step < 1 {
			return RunState{}, fmt.Errorf("action received inconsistent plan state: step=%d completed=%d", state.Step, state.Completed)
		}
		if err := recordEvent(ctx, db, sessionID, "action_completed", spec.ActionNode, state.Step, state.Prompt, "fixed offline action"); err != nil {
			return RunState{}, err
		}
		state.ActionDone = true
		return state, nil
	})
	if err := graph.AddLambdaNode(spec.ActionNode, action); err != nil {
		return nil, fmt.Errorf("add action node %q: %w", spec.ActionNode, err)
	}
	verify := compose.InvokableLambda(func(ctx context.Context, state RunState) (RunState, error) {
		if !state.ActionDone || state.Step != state.Completed+1 {
			return RunState{}, fmt.Errorf("verify received incomplete action: step=%d completed=%d action_done=%t", state.Step, state.Completed, state.ActionDone)
		}
		if err := recordEvent(ctx, db, sessionID, "verification_passed", spec.VerifyNode, state.Step, state.Prompt, "fixed offline assertion"); err != nil {
			return RunState{}, err
		}
		state.Completed = state.Step
		state.ActionDone = false
		if err := recordEvent(ctx, db, sessionID, "step_completed", spec.VerifyNode, state.Completed, state.Prompt, "plan step reached completion boundary"); err != nil {
			return RunState{}, err
		}
		return state, nil
	})
	if err := graph.AddLambdaNode(spec.VerifyNode, verify); err != nil {
		return nil, fmt.Errorf("add verify node %q: %w", spec.VerifyNode, err)
	}
	if err := graph.AddEdge(compose.START, spec.PlanNode); err != nil {
		return nil, fmt.Errorf("connect graph start: %w", err)
	}
	if err := graph.AddEdge(spec.PlanNode, spec.ActionNode); err != nil {
		return nil, fmt.Errorf("connect plan to action: %w", err)
	}
	if err := graph.AddEdge(spec.ActionNode, spec.VerifyNode); err != nil {
		return nil, fmt.Errorf("connect action to verify: %w", err)
	}
	branch := compose.NewGraphBranch(
		func(_ context.Context, state RunState) (string, error) {
			if state.Completed >= state.TotalSteps {
				return compose.END, nil
			}
			return spec.PlanNode, nil
		},
		map[string]bool{spec.PlanNode: true, compose.END: true},
	)
	if err := graph.AddBranch(spec.VerifyNode, branch); err != nil {
		return nil, fmt.Errorf("add verify cycle branch: %w", err)
	}
	runnable, err := graph.Compile(ctx,
		compose.WithGraphName(spec.GraphName),
		compose.WithCheckPointStore(checkpointStore),
		compose.WithInterruptBeforeNodes([]string{spec.PlanNode}),
		compose.WithMaxRunSteps(16),
	)
	if err != nil {
		return nil, fmt.Errorf("compile graph %q: %w", spec.GraphName, err)
	}
	return runnable, nil
}

func seedSession(ctx context.Context, db *sql.DB, sessionID string, spec WorkflowSpec, forkedFrom string) (RunResult, error) {
	graph, err := compileWorkflow(ctx, db, sessionID, spec, sqliteCheckpointStore{db: db})
	if err != nil {
		return RunResult{}, err
	}
	if err := insertSession(ctx, db, sessionID, spec, forkedFrom, "seeding"); err != nil {
		return RunResult{}, err
	}
	if err := recordEvent(ctx, db, sessionID, "session_created", "session", 0, spec.Prompt, spec.Version); err != nil {
		return RunResult{}, err
	}
	initial := RunState{Version: spec.Version, Prompt: spec.Prompt, TotalSteps: spec.TotalSteps}
	_, err = graph.Invoke(ctx, initial, compose.WithCheckPointID(sessionID))
	if _, ok := compose.ExtractInterruptInfo(err); !ok {
		if err == nil {
			return RunResult{}, errors.New("seed invocation finished instead of interrupting before the first plan node")
		}
		_ = updateSessionStatus(ctx, db, sessionID, "failed")
		return RunResult{}, fmt.Errorf("seed graph: %w", err)
	}
	if err := updateSessionStatus(ctx, db, sessionID, "paused"); err != nil {
		return RunResult{}, err
	}
	return makeRunResult(ctx, db, sessionID, "paused")
}

func advanceSession(ctx context.Context, db *sql.DB, sessionID string) (RunResult, error) {
	session, err := loadSession(ctx, db, sessionID)
	if err != nil {
		return RunResult{}, err
	}
	if session.Status != "paused" {
		return RunResult{}, fmt.Errorf("session %q is %s; only paused sessions can advance", sessionID, session.Status)
	}
	if _, err := checkpointBytes(ctx, db, sessionID); err != nil {
		return RunResult{}, err
	}
	graph, err := compileWorkflow(ctx, db, sessionID, session.Spec, sqliteCheckpointStore{db: db})
	if err != nil {
		return RunResult{}, err
	}
	result, invokeErr := graph.Invoke(ctx, RunState{}, compose.WithCheckPointID(sessionID))
	completed, err := completedStepCount(ctx, db, sessionID)
	if err != nil {
		return RunResult{}, err
	}
	status := "complete"
	if _, interrupted := compose.ExtractInterruptInfo(invokeErr); interrupted {
		status = "paused"
	} else if invokeErr != nil {
		return RunResult{}, fmt.Errorf("resume graph for session %q: %w", sessionID, invokeErr)
	} else if result.Completed != session.TotalSteps {
		return RunResult{}, fmt.Errorf("graph finished after %d steps; expected %d", result.Completed, session.TotalSteps)
	}
	if err := updateSessionStatus(ctx, db, sessionID, status); err != nil {
		return RunResult{}, err
	}
	if completed > session.TotalSteps {
		return RunResult{}, fmt.Errorf("session %q recorded %d completed steps, above its limit %d", sessionID, completed, session.TotalSteps)
	}
	return makeRunResult(ctx, db, sessionID, status)
}

func makeRunResult(ctx context.Context, db *sql.DB, sessionID, status string) (RunResult, error) {
	completed, err := completedStepCount(ctx, db, sessionID)
	if err != nil {
		return RunResult{}, err
	}
	instanceID, err := randomInstanceID()
	if err != nil {
		return RunResult{}, err
	}
	return RunResult{
		SessionID:      sessionID,
		Status:         status,
		CompletedSteps: completed,
		ProcessID:      osGetpid(),
		InstanceID:     instanceID,
	}, nil
}

func forkSession(ctx context.Context, db *sql.DB, sourceID, newID, renamePlan string) (map[string]any, error) {
	source, err := loadSession(ctx, db, sourceID)
	if err != nil {
		return nil, err
	}
	if source.Status != "paused" {
		return nil, fmt.Errorf("source session %q is %s; fork requires a paused checkpoint", sourceID, source.Status)
	}
	checkpoint, err := checkpointBytes(ctx, db, sourceID)
	if err != nil {
		return nil, err
	}
	spec := source.Spec
	if renamePlan != "" {
		spec.PlanNode = renamePlan
	}
	if err := validateWorkflow(spec); err != nil {
		return nil, fmt.Errorf("fork workflow snapshot: %w", err)
	}
	if err := insertSession(ctx, db, newID, spec, sourceID, "paused"); err != nil {
		return nil, err
	}
	completed, err := completedStepCount(ctx, db, sourceID)
	if err != nil {
		cleanupFork(ctx, db, newID)
		return nil, err
	}
	if err := recordEvent(ctx, db, newID, "session_forked", "session", completed, spec.Prompt, sourceID); err != nil {
		cleanupFork(ctx, db, newID)
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `UPDATE sessions SET base_completed_steps = ? WHERE id = ?`, completed, newID); err != nil {
		cleanupFork(ctx, db, newID)
		return nil, fmt.Errorf("set fork base progress: %w", err)
	}
	if err := (sqliteCheckpointStore{db: db}).Set(ctx, newID, checkpoint); err != nil {
		cleanupFork(ctx, db, newID)
		return nil, err
	}
	return map[string]any{
		"session":                 newID,
		"forked_from":             sourceID,
		"status":                  "paused",
		"base_completed_steps":    completed,
		"copied_checkpoint_bytes": len(checkpoint),
		"renamed_plan_node":       renamePlan,
	}, nil
}

func cleanupFork(ctx context.Context, db *sql.DB, sessionID string) {
	_, _ = db.ExecContext(ctx, `DELETE FROM checkpoint_store WHERE checkpoint_id = ?`, sessionID)
	_, _ = db.ExecContext(ctx, `DELETE FROM events WHERE session_id = ?`, sessionID)
	_, _ = db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sessionID)
}

func publishWorkflow(ctx context.Context, db *sql.DB, spec WorkflowSpec) error {
	if err := validateWorkflow(spec); err != nil {
		return fmt.Errorf("validate workflow: %w", err)
	}
	if _, err := compileWorkflow(ctx, db, "", spec, newMemoryCheckpointStore()); err != nil {
		return fmt.Errorf("build workflow before publication: %w", err)
	}
	specJSON, err := jsonMarshal(spec)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin publication transaction: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_versions (version, spec_json, published_at) VALUES (?, ?, ?)`,
		spec.Version, string(specJSON), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("store workflow version %q: %w", spec.Version, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO active_workflow (singleton, version) VALUES (1, ?)
		ON CONFLICT(singleton) DO UPDATE SET version = excluded.version`, spec.Version); err != nil {
		return fmt.Errorf("activate workflow version %q: %w", spec.Version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit workflow publication: %w", err)
	}
	return nil
}

func activeWorkflow(ctx context.Context, db *sql.DB) (WorkflowSpec, error) {
	var specJSON string
	err := db.QueryRowContext(ctx, `SELECT w.spec_json FROM active_workflow a JOIN workflow_versions w ON w.version = a.version WHERE a.singleton = 1`).Scan(&specJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkflowSpec{}, errors.New("no active workflow has been published")
	}
	if err != nil {
		return WorkflowSpec{}, fmt.Errorf("load active workflow: %w", err)
	}
	var spec WorkflowSpec
	if err := jsonUnmarshal([]byte(specJSON), &spec); err != nil {
		return WorkflowSpec{}, fmt.Errorf("decode active workflow: %w", err)
	}
	return spec, nil
}

func seedFromActive(ctx context.Context, db *sql.DB, sessionID string) (RunResult, error) {
	spec, err := activeWorkflow(ctx, db)
	if err != nil {
		return RunResult{}, err
	}
	return seedSession(ctx, db, sessionID, spec, "")
}
