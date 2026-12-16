package model

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
)

// A receipt lives only in the route that initiated the editor submission.
// Never create one from a workspace-wide status response or the /jig panel.
type jigReceipt struct {
	id, start, status string
	cursor, revision  int64
	more              bool
}
type jigFeed struct {
	live string
	jigReceipt
	items       []jigEvent
	shown       int
	unavailable bool
}
type jigEvent struct {
	ChildID                              string `json:"child_id"`
	Seq                                  int64
	Step                                 int
	Kind, Node, Task, Reply, File, Check string
}
type jigPage struct {
	ID     string `json:"session_id"`
	Cursor int64
	More   bool
	Events []jigEvent
	query  jigReceipt
	failed bool
}

// Snapshot scalar fields on the UI thread; never share a mutable route with
// the transport goroutine. The next status tick drains at most one page.
func (p *jigPanel) receipts() []jigReceipt {
	if p.catalog == nil {
		return nil
	}
	r := p.routes[p.catalog.ui.currentSessionID()]
	if r == nil {
		return nil
	}
	var out []jigReceipt
	// Rotate so a failed or very long first feed cannot starve later runs.
	for i := range r.feeds {
		f := r.feeds[(i+int(p.seq%uint64(len(r.feeds))))%len(r.feeds)]
		if f.more || f.status != "completed" {
			out = append(out, f.jigReceipt)
		}
	}
	return out
}

func (v *jigResult) loadPage(receipts []jigReceipt, workspace string, do func(string, string, any, any) error) {
	if d := v.delivery; d != nil && d.start && v.accepted {
		receipts = []jigReceipt{{id: v.acceptedID, start: d.startID}}
	}
	for _, q := range receipts {
		if !validJigID(q.id) || q.start == "" {
			continue
		}
		if v.status.ID == q.id {
			if !q.more && q.status == v.status.Status && q.revision == v.status.Revision {
				continue
			}
			q.status, q.revision = v.status.Status, v.status.Revision
		} else {
			var state jigEntry
			for _, s := range v.sessions {
				if s.ID == q.id {
					state = s
					break
				}
			}
			if !q.more && (state.ID == "" || state.Status == q.status && state.Revision == q.revision) {
				continue
			}
			q.status, q.revision = state.Status, state.Revision
		}
		page := &jigPage{query: q}
		body := map[string]any{"start_id": q.start, "workspace_id": workspace, "after": q.cursor}
		page.failed = do("POST", "/v1/sessions/"+q.id+"/timeline", body, page) != nil
		v.page = page
		return
	}
}

func (f *jigFeed) accept(page *jigPage) {
	if page.query.id != f.id || page.query.start != f.start || page.query.cursor != f.cursor {
		return
	}
	f.unavailable = true
	if page.failed || page.ID != f.id || page.Cursor < f.cursor || page.More && page.Cursor == f.cursor {
		return
	}
	last := f.cursor
	for _, e := range page.Events {
		if e.Seq <= last || e.Seq > page.Cursor {
			return
		}
		last = e.Seq
	}
	f.cursor, f.more, f.revision, f.status = page.Cursor, page.More, page.query.revision, page.query.status
	f.items = append(f.items, page.Events...)
	f.unavailable = false
}

func (e jigEvent) cardID(parent string) string {
	if e.Kind == "agent" && validJigID(e.ChildID) {
		return "jig:" + parent + ":child:" + e.ChildID
	}
	return fmt.Sprintf("jig:%s:%d", parent, e.Seq)
}

func (m *UI) updateJigFeed(v jigResult) {
	if d := v.delivery; d != nil && d.start && v.accepted && d.startID != "" && validJigID(v.acceptedID) {
		d.route.feeds = append(d.route.feeds, &jigFeed{jigReceipt: jigReceipt{id: v.acceptedID, start: d.startID, more: true}})
	}
	r := m.jig.routes[m.currentSessionID()]
	if r == nil {
		return
	}
	before := m.chat.Len()
	for _, f := range r.feeds {
		if v.page != nil {
			f.accept(v.page)
		}
		m.restoreJigCards(f)
		m.syncLiveChild(f, v.status)
	}
	if before != m.chat.Len() && m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
}

func (m *UI) restoreJigCards(f *jigFeed) {
	// Native session reload replaces the transcript. Rehydrate from memory,
	// but don't rebuild or collapse existing cards on ordinary refreshes.
	if f.shown > 0 && m.chat.MessageItem(f.items[f.shown-1].cardID(f.id)) == nil {
		f.shown = 0
	}
	for _, e := range f.items[f.shown:] {
		id := e.cardID(f.id)
		item := m.chat.MessageItem(id)
		if item == nil {
			m.chat.AppendMessages(m.jigCard(id, f.id, e))
		} else if child, ok := item.(*chat.AgentToolMessageItem); ok && f.live == id {
			_, result := jigCardData(id, f.id, e)
			child.SetResult(result)
		}
		if f.live == id {
			f.live = ""
		}
	}
	f.shown = len(f.items)
}

func (m *UI) syncLiveChild(f *jigFeed, s jigStatus) {
	var live string
	var e jigEvent
	if s.ID == f.id && s.Active && s.ActiveChild != nil && validJigID(s.ActiveChild.ChildID) {
		e = *s.ActiveChild
		e.Kind = "agent"
		live = e.cardID(f.id)
	}
	if f.live != "" && f.live != live {
		m.chat.RemoveMessage(f.live)
		f.live = ""
	}
	if live != "" && m.chat.MessageItem(live) == nil {
		call, _ := jigCardData(live, f.id, e)
		m.chat.AppendMessages(chat.NewAgentToolMessageItem(m.com.Styles, call, nil, false))
		f.live = live
	}
}

func jigCardData(id, parent string, e jigEvent) (message.ToolCall, *message.ToolResult) {
	title := fmt.Sprintf("Jig %s · %d · %s · %s", shortVersion(parent), e.Step, e.Node, e.Task)
	parts := strings.Split(strings.TrimSpace(e.File+" "+e.Check+" "+e.Reply), "\n")
	for i := range parts {
		parts[i] = jigClean(parts[i])
	}
	content := strings.Join(parts, "\n")
	failed := false
	switch e.Kind {
	case "pending_confirmation":
		content, failed = "结果未知，请先在 Jig Status 核对", true
	case "failed":
		content, failed = "执行失败，请查看 Jig Status", true
	case "command":
		failed = !strings.HasPrefix(e.Check, "exit 0 ")
	}
	input, _ := json.Marshal(map[string]string{"prompt": jigClean(title)})
	call := message.ToolCall{ID: id, Name: "agent", Input: string(input), Finished: true}
	result := &message.ToolResult{ToolCallID: id, Name: call.Name, Content: content, IsError: failed}
	return call, result
}

func (m *UI) jigCard(id, parent string, e jigEvent) chat.MessageItem {
	call, result := jigCardData(id, parent, e)
	if e.Kind != "agent" {
		call.Name, result.Name = "jig_"+e.Kind, "jig_"+e.Kind
		return chat.NewGenericToolMessageItem(m.com.Styles, call, result, false)
	}
	return chat.NewAgentToolMessageItem(m.com.Styles, call, result, false)
}
