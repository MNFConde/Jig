package tui

import (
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
