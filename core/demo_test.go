package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jig/workflow"
)

func TestDemoConversationStreamingFailureAndRecovery(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db := filepath.Join(t.TempDir(), "demo.db")
	unexpectedAgent := func(context.Context, workflow.AgentInput) (string, error) {
		return "", errors.New("injected real agent was called by simulation")
	}
	service, err := OpenWithAgent(ctx, db, unexpectedAgent)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := service.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	demo, err := service.CreateDemo(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	definition, err := service.Workflow(ctx, demo.ID)
	if err != nil || definition.Simulation != "mock-v1" || legacy.WorkflowVersion == demo.WorkflowVersion {
		t.Fatalf("demo snapshot=%+v legacy=%s err=%v", definition, legacy.WorkflowVersion, err)
	}
	for _, text := range []string{"你好", "再说一点", "帮我处理一下", "只是了解演示"} {
		result, inputErr := service.Input(ctx, demo.ID, demo.Revision, text, InputAuto)
		if inputErr != nil {
			t.Fatal(inputErr)
		}
		if text == "帮我处理一下" && result.Kind != "clarification" {
			t.Fatalf("ambiguous input=%+v", result)
		}
		if text != "帮我处理一下" && result.Kind != "conversation" {
			t.Fatalf("conversation=%+v", result)
		}
		demo = result.Session
	}
	input, err := service.Input(ctx, demo.ID, demo.Revision, "模拟失败", InputTask)
	if err != nil {
		t.Fatal(err)
	}
	demo = input.Session
	stream, cancel := service.SubscribeOutput(ctx, demo.ID)
	fragments := make(chan OutputFrame, 20)
	go func() {
		for frame := range stream {
			fragments <- frame
		}
	}()
	demo, err = service.Advance(ctx, demo.ID, demo.Revision)
	if err != nil || demo.Status != "paused" {
		t.Fatalf("first step: state=%+v err=%v", demo, err)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-fragments:
		case <-time.After(time.Second):
			t.Fatal("missing simulated streaming fragments")
		}
	}
	cancel()
	demo, err = service.Advance(ctx, demo.ID, demo.Revision)
	if err == nil || demo.Status != "failed" || !strings.Contains(err.Error(), "模拟失败") {
		t.Fatalf("simulated failure: state=%+v err=%v", demo, err)
	}
	failure, err := service.Failure(ctx, demo.ID)
	if err != nil || len(failure.Recovery) != 1 || failure.Recovery[0] != "retry" {
		t.Fatalf("failure recovery=%+v err=%v", failure, err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	service, err = OpenWithAgent(ctx, db, unexpectedAgent)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	demo, err = service.Retry(ctx, demo.ID, demo.Revision, "")
	if err != nil || demo.Status != "paused" {
		t.Fatalf("retry: state=%+v err=%v", demo, err)
	}
	demo, err = service.Advance(ctx, demo.ID, demo.Revision)
	if err != nil || demo.Status != "completed" {
		t.Fatalf("recovered step: state=%+v err=%v", demo, err)
	}
	_, events, _, err := service.ReadEventBatch(ctx, demo.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var calls, results, failures int
	for _, event := range events {
		switch event.Type {
		case "mock_tool_call", "mock_tool_result":
			var data struct {
				Simulated bool `json:"simulated"`
			}
			if json.Unmarshal(event.Data, &data) != nil || !data.Simulated {
				t.Fatalf("unmarked tool event: %+v", event)
			}
			if event.Type == "mock_tool_call" {
				calls++
			} else {
				results++
			}
		case "failure_diagnostic":
			if strings.Contains(string(event.Data), "demo_failure") {
				failures++
			}
		}
	}
	if calls < 2 || calls != results || failures != 1 {
		t.Fatalf("calls=%d results=%d failures=%d", calls, results, failures)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("demo modified work directory: %v %v", entries, err)
	}
	old, err := service.Workflow(ctx, legacy.ID)
	if err != nil || old.Simulation != "" {
		t.Fatalf("legacy snapshot changed: %+v %v", old, err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	service, err = Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	legacy, err = service.Advance(ctx, legacy.ID, legacy.Revision)
	if err != nil || legacy.Status != "completed" {
		t.Fatalf("legacy fixed agent did not resume: %+v %v", legacy, err)
	}
}

func TestSimulationRejectsModelAndCommands(t *testing.T) {
	var definition workflow.Definition
	if err := json.Unmarshal(DefaultWorkflow(), &definition); err != nil {
		t.Fatal(err)
	}
	definition.Simulation = "mock-v1"
	definition.Model = &workflow.ModelConfig{Model: "real", BaseURL: "http://localhost/v1"}
	raw, _ := json.Marshal(definition)
	if _, err := workflow.Parse(raw); err == nil {
		t.Fatal("simulation accepted a real model")
	}
	definition.Model = nil
	definition.Nodes[2] = workflow.Node{ID: "work", Kind: workflow.KindCommand, Argv: []string{"echo"}}
	raw, _ = json.Marshal(definition)
	if _, err := workflow.Parse(raw); err == nil {
		t.Fatal("simulation accepted a command")
	}
}
