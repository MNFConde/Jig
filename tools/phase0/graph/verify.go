package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type verificationSummary struct {
	Go           string         `json:"go"`
	Eino         string         `json:"eino"`
	SQLiteDriver string         `json:"sqlite_driver"`
	SQLite       string         `json:"sqlite_runtime"`
	ScratchRoot  string         `json:"scratch_root"`
	Stage01      map[string]any `json:"stage_0_1"`
	Stage02      map[string]any `json:"stage_0_2"`
	Stage03      map[string]any `json:"stage_0_3"`
	Stage06      map[string]any `json:"stage_0_6"`
	NotRun       []string       `json:"not_run"`
}

func verifyAll(keepDir string) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("verification requires Linux so its SQLite files land on a native Linux filesystem; got %s", runtime.GOOS)
	}
	if runtime.Version() != "go1.27.4" {
		return fmt.Errorf("verification requires Go go1.27.4; got %s", runtime.Version())
	}
	root, cleanup, err := verificationDirectory(keepDir)
	if err != nil {
		return err
	}
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	stage02, err := verifyCrossProcessResume(ctx, root)
	if err != nil {
		return fmt.Errorf("stage 0.2 cross-process resume: %w", err)
	}
	stage03, err := verifyForkAndTopology(ctx, root)
	if err != nil {
		return fmt.Errorf("stage 0.3 forks and topology: %w", err)
	}
	stage06, err := verifyPublication(ctx, root)
	if err != nil {
		return fmt.Errorf("stage 0.6 publication: %w", err)
	}
	db, err := openDatabase(filepath.Join(root, "restart.sqlite"))
	if err != nil {
		return err
	}
	sqliteVer, err := sqliteVersion(ctx, db)
	closeErr := db.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return fmt.Errorf("close verification database: %w", closeErr)
	}
	summary := verificationSummary{
		Go:           runtime.Version(),
		Eino:         einoVersion,
		SQLiteDriver: sqliteDriverVersion,
		SQLite:       sqliteVer,
		ScratchRoot:  root,
		Stage01: map[string]any{
			"status":           "passed",
			"operating_system": runtime.GOOS + "/" + runtime.GOARCH,
			"scratch_db":       filepath.Join(root, "restart.sqlite"),
			"go":               runtime.Version(),
			"eino":             einoVersion,
			"sqlite_driver":    sqliteDriverVersion,
			"sqlite_runtime":   sqliteVer,
		},
		Stage02: stage02,
		Stage03: stage03,
		Stage06: stage06,
		NotRun:  []string{"0.4 concurrent writers", "0.5 crash recovery", "0.7 real model/tool/sub-agent (provider credentials absent)", "0.8 timing baseline"},
	}
	return writeJSON(summary)
}

func verificationDirectory(keepDir string) (string, func(), error) {
	if keepDir != "" {
		abs, err := filepath.Abs(keepDir)
		if err != nil {
			return "", func() {}, fmt.Errorf("resolve verification directory: %w", err)
		}
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return "", func() {}, fmt.Errorf("create verification directory: %w", err)
		}
		root, err := os.MkdirTemp(abs, "run-")
		if err != nil {
			return "", func() {}, fmt.Errorf("create retained verification run: %w", err)
		}
		return root, func() {}, nil
	}
	root, err := os.MkdirTemp("/tmp", "jig-graph-probe-")
	if err != nil {
		return "", func() {}, fmt.Errorf("create scratch directory under /tmp: %w", err)
	}
	return root, func() { _ = os.RemoveAll(root) }, nil
}

func verifyCrossProcessResume(ctx context.Context, root string) (map[string]any, error) {
	dbPath := filepath.Join(root, "restart.sqlite")
	seeded, err := runChildAs[RunResult](ctx, "seed", "--db", dbPath, "--session", "restart", "--steps", "2", "--prompt", "snapshot prompt v1")
	if err != nil {
		return nil, err
	}
	first, err := runChildAs[RunResult](ctx, "step", "--db", dbPath, "--session", "restart")
	if err != nil {
		return nil, err
	}
	second, err := runChildAs[RunResult](ctx, "step", "--db", dbPath, "--session", "restart")
	if err != nil {
		return nil, err
	}
	if seeded.Status != "paused" || seeded.CompletedSteps != 0 {
		return nil, fmt.Errorf("seed expected paused/0, got %s/%d", seeded.Status, seeded.CompletedSteps)
	}
	if first.Status != "paused" || first.CompletedSteps != 1 {
		return nil, fmt.Errorf("first process expected paused/1, got %s/%d", first.Status, first.CompletedSteps)
	}
	if second.Status != "complete" || second.CompletedSteps != 2 {
		return nil, fmt.Errorf("second process expected complete/2, got %s/%d", second.Status, second.CompletedSteps)
	}
	if seeded.ProcessID == first.ProcessID || first.ProcessID == second.ProcessID || seeded.InstanceID == first.InstanceID || first.InstanceID == second.InstanceID {
		return nil, errors.New("seed, first step, and second step did not report distinct process instances")
	}
	db, err := openDatabase(dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	events, err := readEvents(ctx, db, "restart")
	if err != nil {
		return nil, err
	}
	if err := assertEventOrder(events, []string{
		"session_created",
		"plan_started:1", "action_completed:1", "verification_passed:1", "step_completed:1",
		"plan_started:2", "action_completed:2", "verification_passed:2", "step_completed:2",
	}); err != nil {
		return nil, err
	}
	if countEvents(events, "plan_started", 1) != 1 || countEvents(events, "action_completed", 1) != 1 || countEvents(events, "step_completed", 1) != 1 {
		return nil, errors.New("first plan step ran more than once or did not complete exactly once")
	}
	if countEvents(events, "plan_started", 3) != 0 {
		return nil, errors.New("final plan step paused before completion and would need a redundant third CLI step")
	}
	for _, event := range events {
		if event.Type != "session_created" && event.Prompt != "snapshot prompt v1" {
			return nil, fmt.Errorf("prompt changed during process restart at event %d: %q", event.Sequence, event.Prompt)
		}
	}
	return map[string]any{
		"status":              "passed",
		"process_ids":         []int{seeded.ProcessID, first.ProcessID, second.ProcessID},
		"process_instances":   []string{seeded.InstanceID, first.InstanceID, second.InstanceID},
		"first_process":       first.Status,
		"second_process":      second.Status,
		"completed_steps":     second.CompletedSteps,
		"event_order":         eventLabels(events),
		"first_step_reruns":   0,
		"redundant_final_run": false,
	}, nil
}

func verifyForkAndTopology(ctx context.Context, root string) (map[string]any, error) {
	dbPath := filepath.Join(root, "forks.sqlite")
	if _, err := runChildAs[RunResult](ctx, "seed", "--db", dbPath, "--session", "parent", "--steps", "2"); err != nil {
		return nil, err
	}
	first, err := runChildAs[RunResult](ctx, "step", "--db", dbPath, "--session", "parent")
	if err != nil {
		return nil, err
	}
	if first.Status != "paused" || first.CompletedSteps != 1 {
		return nil, fmt.Errorf("parent checkpoint should follow completed step 1; got %s/%d", first.Status, first.CompletedSteps)
	}
	for _, id := range []string{"fork-a", "fork-b", "renamed", "pinned"} {
		args := []string{"fork", "--db", dbPath, "--from", "parent", "--session", id}
		if id == "renamed" {
			args = append(args, "--rename-plan", "plan_renamed")
		}
		if _, err := runChildAs[map[string]any](ctx, args...); err != nil {
			return nil, err
		}
	}
	db, err := openDatabase(dbPath)
	if err != nil {
		return nil, err
	}
	historical, err := checkpointBytes(ctx, db, "parent")
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	for _, id := range []string{"fork-a", "fork-b", "renamed", "pinned"} {
		copy, err := checkpointBytes(ctx, db, id)
		if err != nil {
			_ = db.Close()
			return nil, err
		}
		if !bytes.Equal(historical, copy) {
			_ = db.Close()
			return nil, fmt.Errorf("fork %q did not receive an identical historical checkpoint", id)
		}
	}
	_ = db.Close()

	_, wrongErr := runChild(ctx, "step", "--db", dbPath, "--session", "renamed")
	if wrongErr == nil {
		return nil, errors.New("renamed node topology unexpectedly accepted the original checkpoint")
	}
	db, err = openDatabase(dbPath)
	if err != nil {
		return nil, err
	}
	wrongSession, err := loadSession(ctx, db, "renamed")
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if wrongSession.Status != "paused" {
		_ = db.Close()
		return nil, fmt.Errorf("failed renamed restore changed session status to %s", wrongSession.Status)
	}
	wrongEvents, err := readEvents(ctx, db, "renamed")
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if countEvents(wrongEvents, "plan_started", 2) != 0 {
		_ = db.Close()
		return nil, errors.New("wrong topology executed a plan node before rejecting the checkpoint")
	}
	wrongCheckpoint, err := checkpointBytes(ctx, db, "renamed")
	_ = db.Close()
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(historical, wrongCheckpoint) {
		return nil, errors.New("wrong topology failure overwrote its copied checkpoint")
	}

	pinned, err := runChildAs[RunResult](ctx, "step", "--db", dbPath, "--session", "pinned")
	if err != nil {
		return nil, err
	}
	if pinned.Status != "complete" || pinned.CompletedSteps != 2 {
		return nil, fmt.Errorf("pinned original graph did not complete step 2: %s/%d", pinned.Status, pinned.CompletedSteps)
	}
	parentStep, err := runChildAs[RunResult](ctx, "step", "--db", dbPath, "--session", "parent")
	if err != nil {
		return nil, err
	}
	if parentStep.Status != "complete" || parentStep.CompletedSteps != 2 {
		return nil, fmt.Errorf("parent did not complete after its second process: %s/%d", parentStep.Status, parentStep.CompletedSteps)
	}
	parentBeforeBranches, err := readSessionEvents(ctx, dbPath, "parent")
	if err != nil {
		return nil, err
	}
	for _, id := range []string{"fork-a", "fork-b"} {
		forkResult, err := runChildAs[RunResult](ctx, "step", "--db", dbPath, "--session", id)
		if err != nil {
			return nil, err
		}
		if forkResult.Status != "complete" || forkResult.CompletedSteps != 2 {
			return nil, fmt.Errorf("fork %q did not independently complete its copied second step: %s/%d", id, forkResult.Status, forkResult.CompletedSteps)
		}
	}
	parentAfterBranches, err := readSessionEvents(ctx, dbPath, "parent")
	if err != nil {
		return nil, err
	}
	if !equalEvents(parentBeforeBranches, parentAfterBranches) {
		return nil, errors.New("advancing fork sessions changed the parent session history")
	}
	return map[string]any{
		"status":                       "passed",
		"copied_checkpoint_bytes":      len(historical),
		"fork_ids":                     []string{"fork-a", "fork-b"},
		"forks_advanced_independently": true,
		"parent_completed_steps":       parentStep.CompletedSteps,
		"renamed_topology":             "rejected before node execution; checkpoint unchanged",
		"pinned_original_topology":     pinned.Status,
		"renamed_error":                conciseError(wrongErr),
	}, nil
}

func verifyPublication(ctx context.Context, root string) (map[string]any, error) {
	db, err := openDatabase(filepath.Join(root, "publication.sqlite"))
	if err != nil {
		return nil, err
	}
	defer db.Close()

	oldSpec := defaultWorkflow()
	oldSpec.TotalSteps = 1
	if err := publishWorkflow(ctx, db, oldSpec); err != nil {
		return nil, err
	}
	oldSession, err := seedFromActive(ctx, db, "old-session")
	if err != nil {
		return nil, err
	}
	newSpec := WorkflowSpec{
		Version:    "wf-v2",
		Prompt:     "Use the published replacement prompt.",
		GraphName:  oldSpec.GraphName,
		PlanNode:   "plan_v2",
		ActionNode: "act_v2",
		VerifyNode: "verify_v2",
		TotalSteps: 1,
	}
	if err := publishWorkflow(ctx, db, newSpec); err != nil {
		return nil, err
	}
	newSession, err := seedFromActive(ctx, db, "new-session")
	if err != nil {
		return nil, err
	}
	invalidConfig := newSpec
	invalidConfig.Version = "wf-invalid-config"
	invalidConfig.Prompt = ""
	if err := publishWorkflow(ctx, db, invalidConfig); err == nil {
		return nil, errors.New("invalid prompt workflow publication unexpectedly succeeded")
	}
	invalidGraph := newSpec
	invalidGraph.Version = "wf-invalid-graph"
	invalidGraph.ActionNode = invalidGraph.PlanNode
	if err := publishWorkflow(ctx, db, invalidGraph); err == nil {
		return nil, errors.New("duplicate-node graph publication unexpectedly succeeded")
	}
	active, err := activeWorkflow(ctx, db)
	if err != nil {
		return nil, err
	}
	if active.Version != newSpec.Version {
		return nil, fmt.Errorf("failed publication changed active version to %q", active.Version)
	}
	oldStep, err := advanceSession(ctx, db, oldSession.SessionID)
	if err != nil {
		return nil, err
	}
	newStep, err := advanceSession(ctx, db, newSession.SessionID)
	if err != nil {
		return nil, err
	}
	if oldStep.Status != "complete" || newStep.Status != "complete" {
		return nil, fmt.Errorf("single-step publication sessions not complete: old=%s new=%s", oldStep.Status, newStep.Status)
	}
	if oldStep.ProcessID != newStep.ProcessID || oldStep.ProcessID != os.Getpid() {
		return nil, errors.New("publication verification did not run both session advances in the same process")
	}
	oldEvents, err := readEvents(ctx, db, oldSession.SessionID)
	if err != nil {
		return nil, err
	}
	newEvents, err := readEvents(ctx, db, newSession.SessionID)
	if err != nil {
		return nil, err
	}
	oldPlan, oldOK := findEvent(oldEvents, "plan_started")
	newPlan, newOK := findEvent(newEvents, "plan_started")
	if !oldOK || oldPlan.Prompt != oldSpec.Prompt || oldPlan.Node != oldSpec.PlanNode {
		return nil, fmt.Errorf("old session did not restore its original prompt and graph: %+v", oldPlan)
	}
	if !newOK || newPlan.Prompt != newSpec.Prompt || newPlan.Node != newSpec.PlanNode {
		return nil, fmt.Errorf("new session did not use the published prompt and graph: %+v", newPlan)
	}
	return map[string]any{
		"status":                   "passed",
		"same_process_id":          oldStep.ProcessID,
		"old_session_version":      oldSpec.Version,
		"old_session_prompt":       oldPlan.Prompt,
		"new_session_version":      newSpec.Version,
		"new_session_prompt":       newPlan.Prompt,
		"invalid_config_unchanged": active.Version == newSpec.Version,
		"invalid_graph_unchanged":  active.Version == newSpec.Version,
	}, nil
}

func runChildAs[T any](ctx context.Context, args ...string) (T, error) {
	var value T
	output, err := runChild(ctx, args...)
	if err != nil {
		return value, fmt.Errorf("child %s failed: %s: %w", strings.Join(args, " "), conciseError(err), err)
	}
	if err := json.Unmarshal(output, &value); err != nil {
		return value, fmt.Errorf("decode child %s output %q: %w", strings.Join(args, " "), string(output), err)
	}
	return value, nil
}

func runChild(ctx context.Context, args ...string) ([]byte, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find probe executable: %w", err)
	}
	childCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	command := exec.CommandContext(childCtx, executable, args...)
	output, err := command.Output()
	if err != nil {
		if childCtx.Err() != nil {
			return output, fmt.Errorf("child process timed out: %w", childCtx.Err())
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			output = append(output, exitErr.Stderr...)
		}
		return output, fmt.Errorf("exit: %w; output: %s", err, strings.TrimSpace(string(output)))
	}
	return output, nil
}

func assertEventOrder(events []Event, expected []string) error {
	actual := make([]string, 0, len(events))
	for _, event := range events {
		label := event.Type
		if event.Step > 0 && event.Type != "session_created" {
			label = fmt.Sprintf("%s:%d", event.Type, event.Step)
		}
		actual = append(actual, label)
	}
	if len(actual) != len(expected) {
		return fmt.Errorf("event count mismatch: got %v, expected %v", actual, expected)
	}
	for i := range expected {
		if actual[i] != expected[i] {
			return fmt.Errorf("event order mismatch at %d: got %v, expected %v", i, actual, expected)
		}
	}
	return nil
}

func countEvents(events []Event, eventType string, step int) int {
	count := 0
	for _, event := range events {
		if event.Type == eventType && event.Step == step {
			count++
		}
	}
	return count
}

func eventLabels(events []Event) []string {
	labels := make([]string, 0, len(events))
	for _, event := range events {
		if event.Type == "session_created" {
			labels = append(labels, event.Type)
		} else {
			labels = append(labels, fmt.Sprintf("%s:%d", event.Type, event.Step))
		}
	}
	return labels
}

func readSessionEvents(ctx context.Context, dbPath, sessionID string) ([]Event, error) {
	db, err := openDatabase(dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return readEvents(ctx, db, sessionID)
}

func equalEvents(left, right []Event) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func findEvent(events []Event, eventType string) (Event, bool) {
	for _, event := range events {
		if event.Type == eventType {
			return event, true
		}
	}
	return Event{}, false
}

func conciseError(err error) string {
	if err == nil {
		return ""
	}
	message := strings.TrimSpace(err.Error())
	if len(message) > 300 {
		return message[:300] + "..."
	}
	return message
}
