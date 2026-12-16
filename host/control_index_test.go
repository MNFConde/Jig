//go:build linux || darwin

package host

import (
	"strings"
	"testing"
	"unicode/utf8"

	"jig/core"
	"jig/session"
)

func TestSessionDetailIncludesTaskAndSteps(t *testing.T) {
	h := launchFixture(t, privateRoot(t), privateRoot(t), &fixture{})
	defer h.Close()

	state, err := h.service.Create(t.Context(), h.dir)
	if err != nil {
		t.Fatal(err)
	}
	state, err = h.service.Append(t.Context(), state.ID, state.Revision, "review the latest change")
	if err != nil {
		t.Fatal(err)
	}

	detail := send(t, h, "/v1/sessions/"+state.ID+"?workspace_id="+h.id, nil, 200)
	if detail["task"] != "review the latest change" {
		t.Fatalf("task = %v", detail["task"])
	}
	steps, ok := detail["steps"].([]any)
	if !ok || len(steps) != 2 || steps[0] != "Inspect" || steps[1] != "Summarize" {
		t.Fatalf("steps = %#v", detail["steps"])
	}
	if detail["step"] != float64(0) {
		t.Fatalf("existing step field changed: %v", detail["step"])
	}
}

func TestSessionIndexIsBoundedFilteredAndNewestFirst(t *testing.T) {
	h := launchFixture(t, privateRoot(t), privateRoot(t), &fixture{})
	defer h.Close()

	create := func(dir, task string) session.Session {
		t.Helper()
		state, err := h.service.Create(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		state, err = h.service.Append(t.Context(), state.ID, state.Revision, task)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	for range 51 {
		if _, err := h.service.Create(t.Context(), h.dir); err != nil {
			t.Fatal(err)
		}
	}
	older := create(h.dir, "older task"+strings.Repeat("x", 600))
	_ = create(privateRoot(t), "other directory task")
	newer := create(h.dir, "newer task")
	h.mu.Lock()
	h.jobs[newer.ID] = &job{prompt: &prompt{ID: "pending"}}
	h.mu.Unlock()

	index := send(t, h, "/v1/sessions?workspace_id="+h.id, nil, 200)
	items, ok := index["sessions"].([]any)
	if !ok || len(items) != sessionIndexLimit {
		t.Fatalf("sessions = %#v", index["sessions"])
	}
	first, ok := items[0].(map[string]any)
	if !ok || first["session_id"] != newer.ID || first["revision"] != float64(newer.Revision) || first["task"] != "newer task" || first["status"] != "ready" || first["pending"] != true {
		t.Fatalf("newest session = %#v", items[0])
	}
	second, ok := items[1].(map[string]any)
	preview, _ := second["task"].(string)
	if !ok || second["session_id"] != older.ID || !strings.HasPrefix(preview, "older task") || len(preview) > sessionTaskPreviewBytes || !strings.HasSuffix(preview, "…") || second["status"] != "ready" || second["pending"] != false {
		t.Fatalf("older session = %#v", items[1])
	}
	send(t, h, "/v1/sessions", nil, 403)
}

func TestIndexGeneratedPlanAndQueryFailures(t *testing.T) {
	f := &generatedRemote{valid: true}
	h, err := open(t.Context(), privateRoot(t), privateRoot(t), core.DefaultWorkflow(), nil, func() remote { return f })
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()
	empty, err := h.service.Create(ctx, h.dir)
	if err != nil {
		t.Fatal(err)
	}
	if task, err := h.task(ctx, empty.ID); err != nil || task != "" {
		t.Fatal(task, err)
	}
	if _, err := h.steps(ctx, session.Session{ID: "missing"}); err == nil {
		t.Fatal("missing workflow")
	}
	start := startRequest(h)
	id := send(t, h, "/v1/start", &start, 202)["session_id"].(string)
	waitState(t, h, id, "completed")
	path := "/v1/sessions/" + id + "?workspace_id=" + h.id
	detail := send(t, h, path, nil, 200)
	steps, ok := detail["steps"].([]any)
	if !ok || len(steps) != 1 || steps[0] != "Task" {
		t.Fatal(detail)
	}
	if _, err := h.db.Exec("UPDATE checkpoint_plans SET steps='invalid' WHERE session_id=?", id); err != nil {
		t.Fatal(err)
	}
	send(t, h, path, nil, 503)
	if _, err := h.db.Exec("UPDATE events SET data='invalid' WHERE session_id=? AND event_type='message'", id); err != nil {
		t.Fatal(err)
	}
	send(t, h, path, nil, 503)
	send(t, h, "/v1/sessions?workspace_id="+h.id, nil, 503)
	if _, err := h.db.Exec("DROP TABLE events"); err != nil {
		t.Fatal(err)
	}
	send(t, h, "/v1/sessions?workspace_id="+h.id, nil, 503)
	if _, err := h.task(ctx, id); err == nil {
		t.Fatal("missing event store")
	}
}

func TestJigPreviewRuneBoundaries(t *testing.T) {
	const text = "文"
	for _, v := range []string{taskPreview(strings.Repeat(text, 200)), sourcePreview([]byte(strings.Repeat(text, 100)))} {
		if !utf8.ValidString(v) || !strings.HasSuffix(v, "…") {
			t.Fatal(v)
		}
	}
}
