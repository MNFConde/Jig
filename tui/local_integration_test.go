package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jig/core"
	"jig/workflow"
)

// The local UI adapter must expose committed events and resume the same pinned workflow.
func TestLocalBackendSessionResumeAndSubscription(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	service, err := core.Open(ctx, filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	definitionBytes, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PublishWorkflow(ctx, definitionBytes); err != nil {
		t.Fatal(err)
	}
	backend := LocalBackend{Service: service}
	created, err := backend.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	definition, err := backend.Workflow(ctx, created.ID)
	if err != nil || definition.Version != created.WorkflowVersion {
		t.Fatalf("workflow=%+v err=%v", definition, err)
	}
	sessions, err := backend.RecentSessions(ctx)
	if err != nil || len(sessions) != 1 || sessions[0].ID != created.ID {
		t.Fatalf("sessions=%+v err=%v", sessions, err)
	}
	stream, cancel := backend.Subscribe(ctx, created.ID, 0)
	added, err := backend.Append(ctx, created.ID, created.Revision, "inspect")
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	paused, err := backend.Advance(ctx, created.ID, added.Revision)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if paused.Status != "paused" {
		cancel()
		t.Fatalf("advance=%+v", paused)
	}
	state, events, cursor, err := backend.ReadEventBatch(ctx, created.ID, 0)
	if err != nil || state.Revision != paused.Revision || len(events) == 0 || cursor == 0 {
		cancel()
		t.Fatalf("state=%+v events=%d cursor=%d err=%v", state, len(events), cursor, err)
	}
	select {
	case item := <-stream:
		if item.Event == nil {
			cancel()
			t.Fatalf("stream item=%+v", item)
		}
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("no committed event delivered")
	}
	cancel()
	for range stream {
	}
	reloaded, err := backend.Status(ctx, created.ID)
	if err != nil || reloaded.CheckpointID != paused.CheckpointID {
		t.Fatalf("status=%+v err=%v", reloaded, err)
	}
	resumed, err := backend.Advance(ctx, created.ID, reloaded.Revision)
	if err != nil || resumed.WorkflowVersion != created.WorkflowVersion {
		t.Fatalf("resume=%+v err=%v", resumed, err)
	}
}

func TestLocalWorkflowEntryValidatesAndPublishesWithoutChangingPinnedSessions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	service, err := core.Open(ctx, filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	initial, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	firstPublication, err := service.PublishWorkflow(ctx, initial)
	if err != nil {
		t.Fatal(err)
	}
	backend := LocalBackend{Service: service}
	oldSession, err := backend.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	var changed workflow.Definition
	if err := json.Unmarshal(initial, &changed); err != nil {
		t.Fatal(err)
	}
	changed.Steps[0] = "published after the old session"
	draft, err := json.MarshalIndent(changed, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := workflow.Parse(draft)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Version == firstPublication.Version {
		t.Fatal("test draft did not produce a different workflow version")
	}
	m := model{ctx: ctx, backend: backend, state: oldSession}
	m.setWorkflowDraft(draft, "测试草稿")
	validate := m.runWorkflowOperation("validate")
	updated, _ := m.Update(validate())
	m = *updated.(*model)
	active, err := backend.ActiveWorkflow(ctx)
	if err != nil || active.Version != firstPublication.Version || m.workflowValidatedVersion != parsed.Version {
		t.Fatalf("validation changed active/version state: active=%s validated=%s err=%v", active.Version, m.workflowValidatedVersion, err)
	}
	publish := m.runWorkflowOperation("publish")
	updated, _ = m.Update(publish())
	m = *updated.(*model)
	if !strings.Contains(m.status, "发布成功") || !strings.Contains(m.status, shortVersion(parsed.Version)) {
		t.Fatalf("publish status = %q", m.status)
	}
	active, err = backend.ActiveWorkflow(ctx)
	if err != nil || active.Version != parsed.Version {
		t.Fatalf("active workflow = %s err=%v, want %s", active.Version, err, parsed.Version)
	}
	pinned, err := backend.Workflow(ctx, oldSession.ID)
	if err != nil || pinned.Version != oldSession.WorkflowVersion || pinned.Version != firstPublication.Version {
		t.Fatalf("old session changed versions: %+v err=%v", pinned, err)
	}
	newSession, err := backend.Create(ctx, dir)
	if err != nil || newSession.WorkflowVersion != parsed.Version {
		t.Fatalf("new session = %+v err=%v, want version %s", newSession, err, parsed.Version)
	}
}
