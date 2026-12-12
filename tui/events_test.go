package tui

import (
	"context"
	"strings"
	"testing"

	"jig/core"
	"jig/session"
)

func TestObserverRetiresOutputOnceInEitherOrder(t *testing.T) {
	for _, kind := range []string{"paused", "completed", "failed", "pending_confirmation", "clarification_requested"} {
		for _, order := range []string{"stream-first", "refresh-first"} {
			t.Run(kind+"/"+order, func(t *testing.T) {
				m := model{ctx: t.Context(), state: session.Session{ID: "s", Revision: 1}, cursor: 1}
				m.Update(streamMsg{sessionID: "s", item: StreamItem{Output: &core.OutputFrame{Kind: "output_delta", OperationID: "a", NodeID: "agent", Step: 1, Text: "live"}}})
				event := session.Event{Seq: 2, Type: kind}
				stream := streamMsg{sessionID: "s", item: StreamItem{Event: &event}}
				refresh := refreshMsg{sessionID: "s", state: session.Session{ID: "s", Revision: 2, Status: kind}, events: []session.Event{event}, cursor: 2}
				if kind == "clarification_requested" {
					refresh.state.Status = "ready"
					refresh.state.Clarification = &session.Clarification{Text: "which?"}
				}
				if order == "stream-first" {
					m.Update(stream)
				}
				m.Update(refresh)
				m.Update(stream)
				if m.cursor != 2 || len(m.events) != 1 || m.partial.Len() != 0 || m.partialOp != "" || m.activeNode != "" || m.activeStep != 0 || strings.Contains(m.status, "生成中") {
					t.Fatalf("events=%+v cursor=%d partial=%q active=%q status=%q", m.events, m.cursor, m.partial.String(), m.activeNode, m.status)
				}
				want := 0
				if kind == "failed" || kind == "pending_confirmation" {
					want = 1
				}
				if got := strings.Count(strings.Join(m.log, "\n"), "未提交输出"); got != want {
					t.Fatalf("uncommitted output count=%d, want %d", got, want)
				}
			})
		}
	}
}

func TestOutputEndAndOldResponsesCannotRetireNewOutput(t *testing.T) {
	m := model{ctx: t.Context(), backend: &testBackend{}, state: session.Session{ID: "s", Revision: 1}}
	result := m.submit("/run")()
	delta := func(id string, base int64) {
		m.handleOutput(core.OutputFrame{Kind: "output_delta", OperationID: id, BaseRevision: &base, NodeID: "agent", Step: 2, Text: id})
	}
	delta("first", 1)
	delta("next", 2)
	m.handleOutput(core.OutputFrame{Kind: "output_end", OperationID: "first", BaseRevision: new(int64(1))})
	m.Update(result)
	m.applyEvent(session.Event{Seq: 1, Type: "paused"})
	delta("first", 1)
	if m.partial.String() != "next" || m.activeStep != 2 || m.partialOp != "next" {
		t.Fatalf("old response changed new output: %q op=%s step=%d", m.partial.String(), m.partialOp, m.activeStep)
	}
	m.handleOutput(core.OutputFrame{Kind: "output_end", OperationID: "next", BaseRevision: new(int64(2))})
	delta("next", 2)
	if m.partial.Len() != 0 || m.activeNode != "" || strings.Contains(m.status, "生成中") || m.state.Revision != 2 || m.cursor != 1 {
		t.Fatalf("end frame left output or changed durable state: %q status=%s state=%+v", m.partial.String(), m.status, m.state)
	}
	delta("another", 2)
	m.acceptState(session.Session{ID: "s", Revision: 3, Status: "completed"})
	delta("another", 2)
	delta("first", 1)
	if m.partial.Len() != 0 || m.activeNode != "" || strings.Contains(m.status, "生成中") {
		t.Fatal("late fragment resurrected retired output")
	}
}

func TestOutputStreamRepeatedLossAndLegacyFrames(t *testing.T) {
	m := model{ctx: t.Context(), width: 100, height: 30, input: textinputModelForTest(), state: session.Session{ID: "s"}}
	legacy := core.OutputFrame{Kind: "output_delta", OperationID: "legacy", Text: "draft"}
	m.handleOutput(legacy)
	m.applyEvent(session.Event{Seq: 1, Type: "completed"})
	m.handleOutput(legacy)
	if m.partial.Len() != 0 {
		t.Fatal("late legacy fragment was shown")
	}
	legacy.OperationID = "second"
	m.handleOutput(legacy)
	if !strings.Contains(m.View(), "draft") {
		t.Fatal("missing live draft before disconnection")
	}
	for range 5 {
		m.Update(streamMsg{sessionID: "s", item: StreamItem{Error: context.Canceled}})
	}
	if !m.streamLost || strings.Count(m.View(), "[流中断]") != 1 || strings.Contains(m.View(), "draft") || strings.Contains(m.View(), "生成中") {
		t.Fatalf("status=%q log=%v", m.status, m.log)
	}
}
