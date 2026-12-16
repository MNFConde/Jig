package host

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"unicode/utf8"

	"jig/session"
)

const (
	sessionIndexLimit       = 50
	sessionTaskPreviewBytes = 512
)

type indexedSession struct {
	Revision int64  `json:"revision"`
	ID       string `json:"session_id"`
	Task     string `json:"task"`
	Status   string `json:"status"`
	Pending  bool   `json:"pending"`
}

func (h *Host) sessions(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("workspace_id") != h.id || !h.bound() {
		reject(w, 403)
		return
	}
	rows, err := h.db.QueryContext(r.Context(), `SELECT s.session_id,s.status,s.revision,
		COALESCE((SELECT json_extract(e.data,'$.text') FROM events e
			WHERE e.session_id=s.session_id AND e.event_type='message' ORDER BY e.seq LIMIT 1),'')
		FROM sessions s WHERE s.work_dir=? ORDER BY s.rowid DESC LIMIT ?`, h.dir, sessionIndexLimit)
	if err != nil {
		reject(w, 503)
		return
	}
	items := make([]indexedSession, 0, sessionIndexLimit)
	for rows.Next() {
		var item indexedSession
		if err := rows.Scan(&item.ID, &item.Status, &item.Revision, &item.Task); err != nil {
			_ = rows.Close()
			reject(w, 503)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		reject(w, 503)
		return
	}
	if err := rows.Close(); err != nil {
		reject(w, 503)
		return
	}
	for i := range items {
		item := &items[i]
		item.Task = taskPreview(item.Task)
		h.mu.Lock()
		item.Pending = h.jobs[item.ID] != nil && h.jobs[item.ID].prompt != nil
		h.mu.Unlock()
	}
	reply(w, 200, map[string]any{"sessions": items})
}

func (h *Host) task(ctx context.Context, id string) (string, error) {
	var data []byte
	err := h.db.QueryRowContext(ctx, `SELECT data FROM events
		WHERE session_id=? AND event_type='message' ORDER BY seq LIMIT 1`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var message struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &message); err != nil {
		return "", err
	}
	return message.Text, nil
}

func taskPreview(task string) string {
	if len(task) <= sessionTaskPreviewBytes {
		return task
	}
	const ellipsis = "…"
	end := sessionTaskPreviewBytes - len(ellipsis)
	for end > 0 && !utf8.RuneStart(task[end]) {
		end--
	}
	return task[:end] + ellipsis
}

func (h *Host) steps(ctx context.Context, s session.Session) ([]string, error) {
	definition, err := h.service.Workflow(ctx, s.ID)
	if err != nil {
		return nil, err
	}
	if len(definition.Steps) > 0 {
		return append([]string{}, definition.Steps...), nil
	}
	var raw []byte
	err = h.db.QueryRowContext(ctx, `SELECT steps FROM checkpoint_plans
		WHERE session_id=? AND checkpoint_id=?`, s.ID, s.CheckpointID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var plan []session.PlanStep
	if err := json.Unmarshal(raw, &plan); err != nil {
		return nil, err
	}
	steps := make([]string, len(plan))
	for i, step := range plan {
		steps[i] = step.Title
	}
	return steps, nil
}
