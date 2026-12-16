package model

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/x/ansi"
)

func TestJigTimelineChatOwnershipAndReconnection(t *testing.T) {
	u := jigEditorFixture(t)
	u.chat.SetSize(100, 30)
	r := u.jig.route("original")
	sid := strings.Repeat("a", 32)
	d := &jigDelivery{route: r, chat: "original", start: true, startID: "start-receipt"}
	u.textarea.SetValue("another draft")
	v := jigResult{seq: u.jig.seq, delivery: d, accepted: true, acceptedID: sid, write: true, status: jigStatus{ID: sid, Status: "paused", Revision: 4}}
	calls := 0
	read := func(method, path string, body, out any) error {
		calls++
		q := body.(map[string]any)
		if path != "/v1/sessions/"+sid+"/timeline" || method != "POST" || q["start_id"] != d.startID || q["workspace_id"] != "workspace" || q["after"] != int64(0) {
			t.Fatalf("wrong timeline read %s %+v", path, q)
		}
		if calls == 1 {
			return errors.New("disconnected")
		}
		return json.Unmarshal([]byte(`{"session_id":"`+sid+`","cursor":7,"more":true,"events":[{"seq":5,"step":1,"node":"work","kind":"agent","task":"检查中文","reply":"safe\u001b[31m answer"},{"seq":6,"step":1,"node":"verify","kind":"command","check":"exit 0 verified"}]}`), out)
	}
	v.loadPage(nil, "workspace", read)
	u.Update(v)
	u.Update(v) // replay of the same acknowledgement
	if len(r.feeds) != 1 || len(r.runs) != 1 || !r.feeds[0].unavailable || u.chat.Len() != 0 || !strings.Contains(u.jigEditorLine(120), "待重连") {
		t.Fatal("failed read lost its receipt")
	}
	v = jigResult{seq: u.jig.seq, status: v.status}
	v.loadPage(u.jig.receipts(), "workspace", read)
	u.session = &session.Session{ID: "other"}
	u.Update(v)
	if u.chat.Len() != 0 || len(u.jig.receipts()) != 0 || r.feeds[0].cursor != 0 {
		t.Fatal("late page leaked")
	}
	u.session = &session.Session{ID: "original"}
	u.Update(v)
	item, ok := u.chat.MessageItem("jig:" + sid + ":5").(*chat.AgentToolMessageItem)
	if !ok || !item.ToggleExpanded() {
		t.Fatal("missing expandable child")
	}
	rendered := ansi.Strip(item.Render(100))
	if !strings.Contains(rendered, "检查中文") || !strings.Contains(rendered, "answer") || !strings.Contains(rendered, sid[:10]) {
		t.Fatal(rendered)
	}
	if strings.Contains(item.ToolCall().Input, d.startID) || u.chat.Len() != 2 || r.feeds[0].unavailable {
		t.Fatal("bad event projection")
	}
	u.Update(v)
	if u.chat.Len() != 2 || u.chat.MessageItem(item.ID()) != item || u.textarea.Value() != "another draft" || u.focus != uiFocusEditor {
		t.Fatal("duplicate, focus or draft loss")
	}
	v = jigResult{seq: u.jig.seq, status: jigStatus{ID: sid, Status: "completed", Revision: 6}}
	v.loadPage(u.jig.receipts(), "workspace", func(_, _ string, body, out any) error {
		if body.(map[string]any)["after"] != int64(7) {
			t.Fatal("skipped cursor")
		}
		return json.Unmarshal([]byte(`{"session_id":"`+sid+`","cursor":11,"events":[{"seq":9,"step":2,"node":"edit","kind":"agent","file":"result.py","check":"Source replaced"}]}`), out)
	})
	u.Update(v)
	if len(u.jig.receipts()) != 0 || u.chat.Len() != 3 || !strings.Contains(ansi.Strip(u.chat.MessageItemAt(2).Render(100)), "result.py") {
		t.Fatal("missing final file")
	}
	u.chat.ClearMessages()
	u.Update(jigResult{seq: u.jig.seq, status: v.status})
	if u.chat.Len() != 3 {
		t.Fatal("native reload lost cards")
	}
}

func TestJigTimelineRejectsPartialAndStalePages(t *testing.T) {
	q := jigReceipt{id: strings.Repeat("c", 32), start: "grant", cursor: 2}
	for _, page := range []jigPage{
		{query: q, ID: "other", Cursor: 4},
		{query: q, ID: q.id, Cursor: 1},
		{query: q, ID: q.id, Cursor: 2, More: true},
		{query: q, ID: q.id, Cursor: 4, Events: []jigEvent{{Seq: 3}, {Seq: 3}}},
		{query: q, ID: q.id, Cursor: 4, Events: []jigEvent{{Seq: 3}, {Seq: 5}}},
		{query: q, ID: q.id, Cursor: 4, failed: true},
	} {
		f := jigFeed{jigReceipt: q}
		f.accept(&page)
		if f.cursor != 2 || len(f.items) != 0 || !f.unavailable {
			t.Fatal(page)
		}
	}
}

func TestJigTimelineNoPollingIdleOrWorkspaceOnlyRuns(t *testing.T) {
	id := strings.Repeat("b", 32)
	q := jigReceipt{id: id, start: "receipt", status: "paused", revision: 4}
	v := jigResult{status: jigStatus{ID: id, Status: "paused", Revision: 4}}
	unexpected := func(string, string, any, any) error { t.Fatal("redundant read"); return nil }
	v.loadPage([]jigReceipt{q}, "ws", unexpected)
	v.status.ID = strings.Repeat("a", 32)
	if err := json.Unmarshal([]byte(`[{"session_id":"`+id+`","status":"paused","revision":4}]`), &v.sessions); err != nil {
		t.Fatal(err)
	}
	v.loadPage([]jigReceipt{q}, "ws", unexpected)
	// A background run can pause again between two refreshes.
	if err := json.Unmarshal([]byte(`[{"session_id":"`+id+`","status":"paused","revision":8}]`), &v.sessions); err != nil {
		t.Fatal(err)
	}
	v.loadPage([]jigReceipt{q}, "ws", func(_, _ string, _, _ any) error { return nil })
	if v.page == nil || v.page.query.revision != 8 {
		t.Fatal("background step missed")
	}
	v.page = nil
	v.sessions[0].Status = "completed"
	v.loadPage(nil, "ws", unexpected)
	v.loadPage([]jigReceipt{q}, "ws", func(_, path string, _, _ any) error {
		if !strings.Contains(path, id) {
			t.Fatal(path)
		}
		return nil
	})
	if v.page == nil || v.page.query.status != "completed" {
		t.Fatal("background completion missed")
	}
}

func TestJigTimelineFailureCardsAndFairRead(t *testing.T) {
	u := jigEditorFixture(t)
	r := u.jig.route("original")
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	r.feeds = []*jigFeed{{jigReceipt: jigReceipt{id: a, start: "a", more: true}}, {jigReceipt: jigReceipt{id: b, start: "b", more: true}}}
	u.jig.seq = 1
	if got := u.jig.receipts()[0].id; got != b {
		t.Fatal("earlier failed read would starve second run", got)
	}
	for _, kind := range []string{"failed", "pending_confirmation"} {
		item := u.jigCard(kind, a, jigEvent{Kind: kind, Reply: "hidden detail"})
		view := ansi.Strip(item.Render(100))
		if strings.Contains(view, "hidden detail") || !strings.Contains(view, "Jig Status") {
			t.Fatal(view)
		}
	}
}

func TestJigTimelineLiveChildSettlesInPlace(t *testing.T) {
	u := jigEditorFixture(t)
	u.chat.SetSize(100, 30)
	sid, child := strings.Repeat("a", 32), strings.Repeat("c", 32)
	r := u.jig.route("original")
	q := jigReceipt{id: sid, start: "grant"}
	r.feeds = []*jigFeed{{jigReceipt: q}}
	event := jigEvent{ChildID: child, Node: "review", Step: 1, Task: "Inspect", Kind: "agent"}
	s := jigStatus{ID: sid, Active: true, ActiveChild: &event}
	v := jigResult{seq: u.jig.seq, status: s}
	u.Update(v)
	u.Update(v)
	item, ok := u.chat.MessageItemAt(0).(*chat.AgentToolMessageItem)
	if !ok || !item.Spinning() || u.chat.Len() != 1 {
		t.Fatal("no single running child")
	}
	u.Update(jigResult{seq: u.jig.seq, fault: "disconnected"})
	if u.chat.Len() != 0 {
		t.Fatal("stale spinner")
	}
	u.Update(v)
	item = u.chat.MessageItemAt(0).(*chat.AgentToolMessageItem)
	event.Seq, event.Reply = 5, "accepted answer"
	page := &jigPage{query: q, ID: sid, Cursor: 5, Events: []jigEvent{event}}
	u.Update(jigResult{seq: u.jig.seq, status: jigStatus{ID: sid, Status: "paused"}, page: page})
	if u.chat.Len() != 1 || u.chat.MessageItemAt(0) != item || item.Spinning() || !strings.Contains(ansi.Strip(item.Render(100)), "accepted answer") {
		t.Fatal("child replaced or duplicated", item.Render(100))
	}
	// Recovery can recommit a cached phase under another durable sequence.
	q.cursor = 5
	event.Seq = 9
	v = jigResult{seq: u.jig.seq, status: jigStatus{ID: sid, Status: "completed"}, page: &jigPage{query: q, ID: sid, Cursor: 9, Events: []jigEvent{event}}}
	u.Update(v)
	if u.chat.Len() != 1 || u.chat.MessageItemAt(0) != item {
		t.Fatal("cached attempt redrawn")
	}
}
