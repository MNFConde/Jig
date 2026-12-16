//go:build linux || darwin

package host

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"jig/session"

	"github.com/google/uuid"
)

func readTimeline(t *testing.T, h *Host, id, raw string, code int) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.handler().ServeHTTP(w, httptest.NewRequest("POST", "/v1/sessions/"+id+"/timeline", strings.NewReader(raw)))
	if w.Code != code {
		t.Fatalf("timeline: want %d, got %d: %s", code, w.Code, w.Body)
	}
	return w.Body.String()
}

func timelineBody(h *Host, start string, after int64) string {
	return fmt.Sprintf(`{"workspace_id":%q,"start_id":%q,"after":%d}`, h.id, start, after)
}

func TestChatTimelineIsolatedAndResumable(t *testing.T) {
	dir, state := privateRoot(t), privateRoot(t)
	data, err := os.ReadFile("../examples/quickstart.json")
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{}
	launch := func() *Host {
		h, err := openMode(t.Context(), dir, state, data, nil, func() remote { return f }, editPolicy{}, true)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := launch()
	defer func() { h.Close() }()
	q := startRequest(h)
	q.Selected, q.ID = true, uuid.NewString()
	id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	next := waitState(t, h, id, "paused")
	first := timelineBody(h, q.ID, 0)
	result := readTimeline(t, h, id, first, 200)
	if strings.Contains(result, "Plan the request") || strings.Contains(result, q.ID) || strings.Count(result, "private answer") != 1 {
		t.Fatal(result)
	}
	var page struct {
		Parent string `json:"session_id"`
		Cursor int64
		Events []struct {
			Seq                     int64
			Kind, Node, Task, Reply string
			Step                    int
		}
	}
	if err := json.Unmarshal([]byte(result), &page); err != nil || page.Parent != id || len(page.Events) != 1 || page.Events[0].Node != "work" || page.Events[0].Kind != "agent" || page.Events[0].Task != "Inspect" || page.Events[0].Step != 1 || page.Events[0].Seq <= 0 || page.Cursor < page.Events[0].Seq {
		t.Fatal(result, err)
	}
	for _, s := range []string{"", first + " {}", strings.Replace(first, "after", "extra", 1), timelineBody(h, q.ID, -1)} {
		readTimeline(t, h, id, s, 400)
	}
	for _, s := range []string{strings.Replace(first, h.id, "wrong", 1), timelineBody(h, uuid.NewString(), 0), timelineBody(h, "", 0)} {
		readTimeline(t, h, id, s, 403)
	}
	other := q
	other.ID = uuid.NewString()
	otherID := send(t, h, "/v1/start", &other, 202)["session_id"].(string)
	waitState(t, h, otherID, "paused")
	readTimeline(t, h, otherID, first, 403)
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = launch()
	if got := readTimeline(t, h, id, first, 200); got != result {
		t.Fatalf("replay mismatch %s", got)
	}
	before := f.calls.Load()
	next.ID = uuid.NewString()
	send(t, h, "/v1/sessions/"+id+"/continue", &next, 202)
	waitState(t, h, id, "completed")
	readTimeline(t, h, id, timelineBody(h, next.ID, 0), 403)
	second := readTimeline(t, h, id, timelineBody(h, q.ID, page.Cursor), 200)
	if strings.Contains(second, "Inspect") || !strings.Contains(second, "Summarize") || f.calls.Load() != before+1 {
		t.Fatal(second)
	}
}

func TestChatTimelineProjection(t *testing.T) {
	h := &Host{edit: editPolicy{file: "calc.py", writer: "edit"}}
	cases := []struct{ kind, node, raw, want string }{
		{"phase", "edit", `{"agent_response":"Source replaced"}`, "calc.py"},
		{"phase", "edit", `{"agent_response":"Source unchanged"}`, "Source unchanged"},
		{"phase", "edit", `{"agent_response":"secret"}`, ""},
		{"phase", "review", `{"prompt":"secret","agent_response":"reviewed"}`, "reviewed"},
		{"command", "verify", `{"agent_response":"secret","result":{"exit_code":0,"stdout":"secret","stderr":"secret"}}`, "captured"},
		{"command", "verify", `{"result":{"exit_code":1,"stdout":"RED"}}`, "exit 1 RED"},
		{"command", "verify", `{}`, ""},
		{"phase", "review", `{`, ""},
		{"failed", "bad", `{"message":"secret"}`, "failed"},
		{"pending_confirmation", "bad", `{}`, "pending_confirmation"},
		{"message", "", `{"text":"secret"}`, ""},
	}
	for _, tc := range cases {
		item, ok := h.projectEvent(session.Event{Seq: 8, Step: 4, Type: tc.kind, NodeID: tc.node, Data: json.RawMessage(tc.raw)})
		raw, err := json.Marshal(item)
		if err != nil || ok != (tc.want != "") || !strings.Contains(string(raw), tc.want) || strings.Contains(string(raw), "secret") {
			t.Fatalf("%+v: %s %v", tc, raw, err)
		}
	}
	long := replyPreview(strings.Repeat("中", 9000))
	if len(long) > 8192 || !utf8.ValidString(long) || !strings.HasSuffix(long, "…") {
		t.Fatal("unsafe preview")
	}
}

func TestChatTimelinePagination(t *testing.T) {
	f := &fixture{}
	h := launchFixture(t, privateRoot(t), privateRoot(t), f)
	defer h.Close()
	q := startRequest(h)
	q.ID, q.Selected = uuid.NewString(), true
	id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	waitState(t, h, id, "paused")
	readTimeline(t, h, id, timelineBody(h, q.ID, 0), 403)
	h.interactive = true
	for i := 0; i < timelineLimit+1; i++ {
		_, err := h.db.Exec(`INSERT INTO events(session_id,seq,workflow_version,event_type,node_id,step,data)
  SELECT ?,MAX(seq)+1,?,'phase','work',1,? FROM events WHERE session_id=?`, id, h.version, []byte(`{"agent_response":"paged"}`), id)
		if err != nil {
			t.Fatal(err)
		}
	}
	var cursor int64
	count := 0
	for i := 0; i < 2; i++ {
		raw := readTimeline(t, h, id, timelineBody(h, q.ID, cursor), 200)
		var batch struct {
			Events []timelineEntry
			Cursor int64
			More   bool
		}
		if err := json.Unmarshal([]byte(raw), &batch); err != nil || batch.Cursor <= cursor || batch.More != (i == 0) || len(batch.Events) > timelineLimit {
			t.Fatal(err, raw)
		}
		for _, e := range batch.Events {
			if e.Seq <= cursor || e.Seq > batch.Cursor {
				t.Fatal(e)
			}
			if e.Reply == "paged" {
				count++
			}
		}
		cursor = batch.Cursor
	}
	if count != timelineLimit+1 {
		t.Fatal(count)
	}
}
