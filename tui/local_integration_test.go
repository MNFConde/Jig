package tui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jig/core"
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
