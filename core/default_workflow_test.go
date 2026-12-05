package core

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"jig/workflow"
)

func TestDefaultWorkflowInitializationAndModelBinding(t *testing.T) {
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "state.db")
	dir := t.TempDir()
	svc, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.SetDefaultModel(&workflow.ModelConfig{Model: "first", BaseURL: "http://localhost/v1"})
	first, err := svc.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	active, err := svc.ActiveWorkflow(ctx)
	if err != nil || active.Model != nil {
		t.Fatalf("active=%+v err=%v", active, err)
	}
	initial, err := svc.Workflow(ctx, first.ID)
	if err != nil || initial.Model == nil || initial.Model.Model != "first" {
		t.Fatalf("initial=%+v err=%v", initial, err)
	}
	svc.SetDefaultModel(&workflow.ModelConfig{Model: "second", BaseURL: "http://localhost/v1"})
	second, err := svc.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if first.WorkflowVersion == second.WorkflowVersion {
		t.Fatal("model change did not create a new snapshot")
	}
	initial, err = svc.Workflow(ctx, first.ID)
	if err != nil || initial.Model.Model != "first" {
		t.Fatal("old session changed", err)
	}
	if _, err := svc.RestoreDefaultWorkflow(ctx); err != nil {
		t.Fatal(err)
	}
	initial, err = svc.Workflow(ctx, first.ID)
	if err != nil || initial.Model.Model != "first" {
		t.Fatal("restore changed old session", err)
	}
}

func TestConcurrentDefaultInitializationAndCustomPublish(t *testing.T) {
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "state.db")
	dir := t.TempDir()
	a, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	custom := []byte(`{"schema_version":1,"start":"plan","steps":["one"],"nodes":[{"id":"plan","kind":"plan","prompt":"plan"},{"id":"split","kind":"split","prompt":"split"},{"id":"work","kind":"agent","prompt":"work"},{"id":"step_end","kind":"step_end"},{"id":"finish","kind":"finish"}],"edges":[{"from":"plan","to":"split","when":"next"},{"from":"split","to":"work","when":"next"},{"from":"work","to":"step_end","when":"next"},{"from":"step_end","to":"work","when":"more_steps"},{"from":"step_end","to":"finish","when":"done"}]}`)
	var wg sync.WaitGroup
	var createErr, publishErr error
	var pub Publication
	wg.Add(2)
	go func() { defer wg.Done(); _, createErr = a.Create(ctx, dir) }()
	go func() { defer wg.Done(); pub, publishErr = b.PublishWorkflow(ctx, custom) }()
	wg.Wait()
	if createErr != nil || publishErr != nil {
		t.Fatalf("create=%v publish=%v", createErr, publishErr)
	}
	active, err := a.ActiveWorkflow(ctx)
	if err != nil || active.Version != pub.Version {
		t.Fatalf("active=%s published=%s err=%v", active.Version, pub.Version, err)
	}
	a.SetDefaultModel(&workflow.ModelConfig{Model: "ignored", BaseURL: "http://localhost/v1"})
	state, err := a.Create(ctx, dir)
	if err != nil || state.WorkflowVersion != pub.Version {
		t.Fatalf("state=%+v err=%v", state, err)
	}
	reopened, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	restored, err := reopened.Workflow(ctx, state.ID)
	if err != nil || restored.Version != pub.Version {
		t.Fatalf("reopened=%+v err=%v", restored, err)
	}
}
