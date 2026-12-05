package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"jig/core"
	"jig/session"
	"jig/workflow"
)

type testBackend struct {
	appendErr        error
	appendedID       string
	appendedRevision int64
	appendedText     string
	advancedID       string
	advancedRevision int64
	readState        session.Session
	readEvents       []session.Event
	readCursor       int64
	readCalls        int
}

func (b *testBackend) Create(context.Context, string) (session.Session, error) {
	return session.Session{}, nil
}
func (b *testBackend) Status(context.Context, string) (session.Session, error) {
	return session.Session{}, nil
}
func (b *testBackend) Append(_ context.Context, id string, revision int64, text string) (session.Session, error) {
	b.appendedID, b.appendedRevision, b.appendedText = id, revision, text
	return session.Session{ID: id, Revision: revision + 1, Status: "ready"}, b.appendErr
}
func (b *testBackend) Advance(_ context.Context, id string, revision int64) (session.Session, error) {
	b.advancedID, b.advancedRevision = id, revision
	return session.Session{ID: id, Revision: revision + 1, Status: "paused"}, nil
}
func (b *testBackend) Confirm(context.Context, string, int64, string, []byte) (session.Session, error) {
	return session.Session{}, nil
}
func (b *testBackend) Retry(context.Context, string, int64, string) (session.Session, error) {
	return session.Session{}, nil
}
func (b *testBackend) Failure(context.Context, string) (session.Failure, error) {
	return session.Failure{}, nil
}
func (b *testBackend) ReadEventBatch(context.Context, string, int64) (session.Session, []session.Event, int64, error) {
	b.readCalls++
	return b.readState, b.readEvents, b.readCursor, nil
}
func (b *testBackend) Workflow(context.Context, string) (workflow.Definition, error) {
	return workflow.Definition{}, nil
}
func (b *testBackend) Subscribe(context.Context, string, int64) (<-chan StreamItem, func()) {
	return make(chan StreamItem), func() {}
}

func TestTUIShowsLiveOutputAndCurrentStep(t *testing.T) {
	m := model{
		ctx:   context.Background(),
		state: session.Session{ID: "session-a", Revision: 3, Status: "ready"},
		definition: workflow.Definition{
			Steps: []string{"inspect", "verify"},
			Nodes: []workflow.Node{{ID: "agent", Kind: "agent"}, {ID: "finish", Kind: "finish"}},
			Edges: []workflow.Edge{{From: "agent", To: "finish", When: "next"}},
		},
		input:  textinputModelForTest(),
		events: []session.Event{{Seq: 1, Type: "split", Data: []byte(`{"steps":["inspect","verify"]}`)}},
		cursor: 1, width: 100, height: 30,
	}
	m.syncViewport()
	frame := core.OutputFrame{Kind: "output_delta", OperationID: "op-1", NodeID: "agent", Step: 1, Text: "live model text"}
	m.Update(streamMsg{sessionID: "session-a", item: StreamItem{Output: &frame}})
	view := m.View()
	if !strings.Contains(view, "live model text") || !strings.Contains(view, "当前步骤 1/2 · inspect") || !strings.Contains(view, "agent(agent)") {
		t.Fatalf("view did not show live text, current step, and graph: %s", view)
	}
	if m.cursor != 1 {
		t.Fatalf("transient output advanced persistent cursor to %d", m.cursor)
	}
}

func TestSessionShowsBoundModelAndDirectory(t *testing.T) {
	m := model{state: session.Session{ID: "s", WorkDir: "/project"}, input: textinputModelForTest()}
	view := m.View()
	if !strings.Contains(view, "/project") || !strings.Contains(view, "离线演示（固定响应，非真实模型）") {
		t.Fatalf("missing offline status or directory: %s", view)
	}
	m.state.WorkDir = ""
	m.definition.Model = &workflow.ModelConfig{Model: "example"}
	view = m.View()
	if !strings.Contains(view, "未知（服务端未提供）") || !strings.Contains(view, "OpenAI 兼容模型 · example") || strings.Contains(view, "离线演示") {
		t.Fatalf("incorrect remote or model status: %s", view)
	}
}

func TestViewKeepsSessionHeaderVisibleWithLargeGraph(t *testing.T) {
	nodes := []workflow.Node{
		{ID: "plan", Kind: "plan"}, {ID: "split", Kind: "split"},
		{ID: "agent", Kind: "agent"}, {ID: "step_end", Kind: "step_end"},
		{ID: "finish", Kind: "finish"},
	}
	edges := []workflow.Edge{
		{From: "plan", To: "split", When: "next"},
		{From: "split", To: "agent", When: "next"},
		{From: "agent", To: "step_end", When: "next"},
		{From: "step_end", To: "agent", When: "more_steps"},
		{From: "step_end", To: "finish", When: "done"},
	}
	m := model{
		state:      session.Session{ID: "session-a", Revision: 2, Status: "paused"},
		definition: workflow.Definition{Nodes: nodes, Edges: edges},
		events:     []session.Event{{Type: "split", Data: []byte(`{"plan":[{"id":"inspect","title":"Inspect input"},{"id":"verify","title":"Verify output"}]}`)}},
		input:      textinputModelForTest(), width: 140, height: 40,
		status: "推进完成：paused（revision 2）",
	}
	m.syncViewport()
	m.partial.WriteString("transient output chunk")
	view := m.View()
	if !strings.Contains(view, "会话 session-a") || !strings.Contains(view, "paused") || !strings.Contains(view, "revision 2") {
		t.Fatalf("session status header was not rendered: %s", view)
	}
	if rows := strings.Count(view, "\n") + 1; rows > m.height {
		t.Fatalf("view uses %d rows in a %d-row terminal", rows, m.height)
	}
}

func TestSmallTerminalTruncatesLargeGraphAndKeepsInput(t *testing.T) {
	nodes := make([]workflow.Node, 26)
	edges := make([]workflow.Edge, 25)
	for i := range nodes {
		nodes[i] = workflow.Node{ID: fmt.Sprintf("node-%02d", i), Kind: "agent"}
		if i > 0 {
			edges[i-1] = workflow.Edge{From: nodes[i-1].ID, To: nodes[i].ID}
		}
	}
	m := model{
		state:      session.Session{ID: "tiny-term", Revision: 4, Status: "paused"},
		definition: workflow.Definition{Nodes: nodes, Edges: edges},
		input:      textinputModelForTest(), width: 80, height: 12,
		status: "推进已暂停",
	}
	m.syncViewport()
	view := m.View()
	if rows := strings.Count(view, "\n") + 1; rows > m.height {
		t.Fatalf("view uses %d rows in a %d-row terminal: %s", rows, m.height, view)
	}
	for _, want := range []string{"Jig · 交互 TUI", "会话 tiny-term", "paused", "已截断，隐藏", "> "} {
		if !strings.Contains(view, want) {
			t.Errorf("small-terminal view missing %q: %s", want, view)
		}
	}
}

func TestSubmitAppendsUserMessageAtCurrentRevision(t *testing.T) {
	backend := &testBackend{}
	m := model{ctx: context.Background(), backend: backend, state: session.Session{ID: "session-a", Revision: 7, Status: "ready"}}
	cmd := m.submit("please inspect the project")
	if cmd == nil {
		t.Fatal("submit returned no command")
	}
	msg := cmd().(actionMsg)
	updated, _ := m.Update(msg)
	if updated == nil {
		t.Fatal("unexpected model update")
	}
	if backend.appendedID != "session-a" || backend.appendedRevision != 7 || backend.appendedText != "please inspect the project" {
		t.Fatalf("Append got id=%q revision=%d text=%q", backend.appendedID, backend.appendedRevision, backend.appendedText)
	}
}

func TestAdvanceCapturesSessionAndRevisionBeforeAsyncExecution(t *testing.T) {
	backend := &testBackend{}
	m := model{ctx: context.Background(), backend: backend, state: session.Session{ID: "session-a", Revision: 9, Status: "ready"}}
	cmd := m.submit("/run")
	m.state = session.Session{ID: "session-b", Revision: 40, Status: "ready"}
	msg := cmd().(actionMsg)
	if backend.advancedID != "session-a" || backend.advancedRevision != 9 {
		t.Fatalf("Advance got id=%q revision=%d", backend.advancedID, backend.advancedRevision)
	}
	if msg.sessionID != "session-a" || msg.state.ID != "session-a" {
		t.Fatalf("action result = %+v", msg)
	}
}

func TestOldStreamMessageCannotContaminateSwitchedSession(t *testing.T) {
	m := model{state: session.Session{ID: "new-session"}, generation: 4}
	frame := core.OutputFrame{Kind: "output_delta", OperationID: "op-1", NodeID: "agent", Step: 1, Text: "live model text"}
	_, cmd := m.Update(streamMsg{
		generation: 3,
		sessionID:  "old-session",
		item:       StreamItem{Output: &frame},
	})
	if cmd != nil || m.partial.Len() != 0 || m.activeNode != "" {
		t.Fatal("stale stream message changed the active session")
	}
}

func TestOldRefreshCannotOverwriteSwitchedSession(t *testing.T) {
	m := model{state: session.Session{ID: "new-session", Revision: 3}, generation: 4}
	_, cmd := m.Update(refreshMsg{sessionID: "old-session", generation: 3, state: session.Session{ID: "old-session", Revision: 99}})
	if cmd != nil || m.state.ID != "new-session" || m.state.Revision != 3 {
		t.Fatalf("stale refresh changed active session: %+v", m.state)
	}
}

func TestOlderRefreshSnapshotCannotOverwriteNewerEventCursor(t *testing.T) {
	backend := &testBackend{readState: session.Session{ID: "session-a", Revision: 2, Status: "paused"}, readCursor: 7}
	m := model{
		ctx: context.Background(), backend: backend,
		state:  session.Session{ID: "session-a", Revision: 2, Status: "paused"},
		cursor: 7, generation: 2,
	}
	_, cmd := m.Update(refreshMsg{
		sessionID: "session-a", generation: 2, cursor: 1,
		state: session.Session{ID: "session-a", Revision: 1, Status: "ready"},
	})
	if cmd == nil || m.state.Revision != 2 || m.state.Status != "paused" || m.cursor != 7 {
		t.Fatalf("older snapshot overwrote committed state: state=%+v cursor=%d", m.state, m.cursor)
	}
	if backend.readCalls != 0 {
		t.Fatalf("fresh read ran before its command was executed: %d", backend.readCalls)
	}
	newer := cmd().(refreshMsg)
	m.Update(newer)
	if backend.readCalls != 1 || m.state.Revision != 2 || m.state.Status != "paused" {
		t.Fatalf("latest-cursor refresh was not applied: calls=%d state=%+v", backend.readCalls, m.state)
	}
}

func TestSSETransientFramesDoNotAdvanceDurableCursor(t *testing.T) {
	b := &HTTPBackend{}
	out := make(chan StreamItem, 4)
	input := "event: transient\ndata: {\"kind\":\"output_delta\",\"operation_id\":\"op-1\",\"node_id\":\"agent\",\"step\":2,\"text\":\"chunk\"}\n\n" +
		"id: 8\nevent: paused\ndata: {\"seq\":8,\"type\":\"paused\",\"session_id\":\"s\"}\n\n"
	cursor := b.readSSE(context.Background(), strings.NewReader(input), 5, out)
	if cursor != 8 {
		t.Fatalf("cursor = %d, want 8", cursor)
	}
	transient, durable := <-out, <-out
	if transient.Output == nil || transient.Output.Text != "chunk" || transient.Event != nil {
		t.Fatalf("transient frame = %+v", transient)
	}
	if durable.Event == nil || durable.Event.Seq != 8 || durable.Output != nil {
		t.Fatalf("durable frame = %+v", durable)
	}
}

func textinputModelForTest() textinput.Model { return textinput.New() }

var _ tea.Model = (*model)(nil)

func TestTaskStartsOnlyAfterAppendSucceeds(t *testing.T) {
	for _, fail := range []bool{false, true} {
		b := &testBackend{}
		if fail {
			b.appendErr = fmt.Errorf("connection lost")
		}
		m := model{ctx: context.Background(), backend: b, state: session.Session{ID: "s", Revision: 2, Status: "ready"}, demoAllowed: true}
		cmd := m.submit("inspect")
		_, next := m.Update(cmd())
		if fail {
			if b.advancedID != "" {
				t.Fatal("advanced after uncertain append")
			}
			continue
		}
		if next == nil {
			t.Fatal("missing advance")
		}
		msg := next().(actionMsg)
		if b.advancedID != "s" || b.advancedRevision != 3 || msg.err != nil {
			t.Fatalf("advance: %+v", b)
		}
	}
}

func TestPausedEmptyEnterContinues(t *testing.T) {
	b := &testBackend{}
	m := model{ctx: context.Background(), backend: b, state: session.Session{ID: "s", Revision: 4, Status: "paused"}, input: textinputModelForTest(), demoAllowed: true}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("missing continue")
	}
	cmd()
	if b.advancedID != "s" || b.advancedRevision != 4 {
		t.Fatalf("advance: %+v", b)
	}
}

func TestFailureRefreshShowsDiagnosisAndRecovery(t *testing.T) {
	b := &testBackend{}
	m := model{ctx: context.Background(), backend: b, state: session.Session{ID: "s", Status: "failed"}, input: textinputModelForTest()}
	_, cmd := m.Update(refreshMsg{sessionID: "s", state: m.state})
	if cmd == nil {
		t.Fatal("missing failure query")
	}
	_, _ = m.Update(failureMsg{sessionID: "s", failure: session.Failure{Status: "failed", Recovery: []string{"retry"}, Events: []session.Event{{Type: "failure_diagnostic", Data: []byte(`{"code":"model_timeout"}`)}}}})
	if !strings.Contains(m.status, "retry") || !strings.Contains(strings.Join(m.log, "\n"), "model_timeout") || !strings.Contains(strings.Join(m.log, "\n"), "/retry") {
		t.Fatalf("status=%s log=%v", m.status, m.log)
	}
}
