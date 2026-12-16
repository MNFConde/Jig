package host

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"jig/session"
	"jig/workflow"
)

type request struct {
	Workspace  string          `json:"workspace_id"`
	ID         string          `json:"request_id"`
	Workflow   string          `json:"workflow_id,omitempty"`
	Selected   bool            `json:"selected,omitempty"`
	Task       string          `json:"task,omitempty"`
	Checkpoint string          `json:"checkpoint_id,omitempty"`
	Action     string          `json:"action_id,omitempty"`
	Retry      bool            `json:"retry,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Revision   *int64          `json:"revision,omitempty"`
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func reject(w http.ResponseWriter, status int) {
	code := map[int]string{400: "invalid_request", 403: "workspace_mismatch", 404: "session_not_found", 409: "conflict", 426: "unsupported_version", 503: "capability_unavailable"}[status]
	reply(w, status, map[string]string{"code": code, "message": http.StatusText(status)})
}

func (h *Host) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/host", func(w http.ResponseWriter, r *http.Request) {
		if !h.bound() {
			reject(w, 403)
			return
		}
		caps := []string{}
		if h.interactive {
			caps = append(caps, "interactive")
		}
		if h.available(r.Context()) {
			caps = append(caps, "text-only")
			if h.edit.file != "" {
				caps = append(caps, "single-file-edit")
			}
		}
		reply(w, 200, map[string]any{
			"protocol_version": 1, "workspace_id": h.id, "path": h.dir,
			"workflow_id": h.version, "capabilities": caps,
		})
	})
	mux.HandleFunc("GET /v1/workflows", h.workflows)
	mux.HandleFunc("POST /v1/workflows/validate", h.workflows)
	mux.HandleFunc("POST /v1/workflows/publish", h.workflows)
	mux.HandleFunc("GET /v1/sessions", h.sessions)
	mux.HandleFunc("GET /v1/sessions/{id}", h.status)
	mux.HandleFunc("POST /v1/sessions/{id}/answer", h.answer)
	mux.HandleFunc("POST /v1/sessions/{id}/timeline", h.timeline)
	mux.HandleFunc("POST /v1/start", h.control)
	mux.HandleFunc("POST /v1/sessions/{id}/{operation}", h.control)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			reject(w, 400)
		} else {
			reject(w, 426)
		}
	})
	return mux
}

func (h *Host) status(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("workspace_id") != h.id || !h.bound() {
		reject(w, 403)
		return
	}
	id := r.PathValue("id")
	h.mu.Lock()
	j := h.jobs[id]
	active := j != nil
	var p *prompt
	var child *activeChild
	if active {
		p, child = j.prompt, j.child
	}
	cancellable := active && j.stop != nil && !j.cancelled
	s, err := h.service.Status(r.Context(), id)
	h.mu.Unlock()
	if err != nil || s.WorkDir != h.dir {
		reject(w, 404)
		return
	}
	task, err := h.task(r.Context(), id)
	if err != nil {
		reject(w, 503)
		return
	}
	steps, err := h.steps(r.Context(), s)
	if err != nil {
		reject(w, 503)
		return
	}
	var keys []string
	var observation string
	if s.Status == "pending_confirmation" {
		observation = h.observation(r.Context(), id, s.CheckpointID)
		f, err := h.service.Failure(r.Context(), id)
		if err != nil {
			reject(w, 503)
			return
		}
		for _, a := range f.Actions {
			if !a.HasResult {
				keys = append(keys, a.Key)
			}
		}
	}
	var step int
	var node, note string
	_ = h.db.QueryRowContext(r.Context(), "SELECT step,node,note FROM host_progress WHERE session_id=?", id).Scan(&step, &node, &note)
	ops := []string{}
	switch {
	case p != nil:
		ops = append(ops, "answer", "cancel")
	case cancellable:
		ops = append(ops, "cancel")
	case active || s.Clarification != nil:
	case len(keys) > 0:
		ops = append(ops, "confirm", "retry")
	case s.Status == "paused":
		ops = append(ops, "continue", "resume")
	case s.Status == "ready":
		ops = append(ops, "resume")
	}
	reply(w, 200, map[string]any{
		"prompt": p, "step": step, "node": node, "verification": note, "diagnostic": s.Diagnostic,
		"session_id": id, "revision": s.Revision, "checkpoint_id": s.CheckpointID,
		"workflow_version": s.WorkflowVersion, "status": s.Status, "active": active,
		"task": task, "steps": steps, "active_child": child,
		"usage":           h.usage(r.Context(), id),
		"pending_actions": keys, "observation": observation, "operations": ops,
	})
}

func (h *Host) control(w http.ResponseWriter, r *http.Request) {
	var q request
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || strings.TrimSpace(q.ID) == "" || len(q.ID) > 128 {
		reject(w, 400)
		return
	}
	if q.Workspace != h.id || !h.bound() {
		reject(w, 403)
		return
	}
	op, id := r.PathValue("operation"), r.PathValue("id")
	if id == "" {
		op = "start"
	}
	if !q.valid(op, id) {
		reject(w, 400)
		return
	}
	h.mu.Lock()
	accepted, status := h.submit(r.Context(), op, id, q)
	h.mu.Unlock()
	if status != 202 {
		reject(w, status)
		return
	}
	reply(w, 202, map[string]string{"request_id": q.ID, "session_id": accepted})
}

func (q request) valid(op, id string) bool {
	recovery := q.Action != "" || q.Retry || q.Result != nil || q.Revision != nil
	if op == "start" {
		return id == "" && q.Workflow != "" && strings.TrimSpace(q.Task) != "" && q.Checkpoint == "" && !recovery
	}
	if q.Selected || q.Checkpoint == "" || q.Task != "" || q.Workflow != "" {
		return false
	}
	if op == "resume" && recovery {
		return q.Action != "" && q.Revision != nil && q.Retry != (q.Result != nil)
	}
	return !recovery && (op == "continue" || op == "resume" || op == "cancel")
}

func (q request) fingerprint(op, id string) [sha256.Size]byte {
	data, _ := json.Marshal([]any{op, id, q})
	return sha256.Sum256(data)
}

// submit serializes request admission, never model execution. The unique
// reservation survives disconnect and restart before any worker is launched.
func (h *Host) submit(ctx context.Context, op, id string, q request) (string, int) {
	digest := q.fingerprint(op, id)
	var previous string
	var fingerprint []byte
	err := h.db.QueryRowContext(ctx, "SELECT session_id,fingerprint FROM host_requests WHERE request_id=?", q.ID).Scan(&previous, &fingerprint)
	if err == nil {
		if string(fingerprint) != string(digest[:]) {
			return "", 409
		}
		return previous, 202
	}
	if !errors.Is(err, sql.ErrNoRows) || h.ctx.Err() != nil {
		return "", 503
	}
	var s session.Session
	if op == "start" {
		if _, ok := h.definition(ctx, q.Workflow); !ok || (!q.Selected && q.Workflow != h.version) {
			return "", 409
		}
		if !h.available(ctx) {
			return "", 503
		}
		s, err = h.service.CreateHosted(ctx, h.dir, q.Workflow)
		if err == nil {
			s, err = h.service.Append(ctx, s.ID, s.Revision, q.Task)
		}
		if err != nil {
			return "", 503
		}
	} else {
		s, err = h.service.Status(ctx, id)
		if err != nil || s.WorkDir != h.dir {
			return "", 404
		}
		if s.CheckpointID != q.Checkpoint {
			return "", 409
		}
		j := h.jobs[id]
		if op == "cancel" {
			if j == nil || j.stop == nil || j.cancelled {
				return "", 409
			}
		} else {
			if j != nil || s.Clarification != nil {
				return "", 409
			}
			if status := h.canAdvance(ctx, s, q, op); status != 0 {
				return "", status
			}
		}
	}
	if _, err = h.db.ExecContext(ctx, "INSERT INTO host_requests VALUES(?,?,?)", q.ID, digest[:], s.ID); err != nil {
		return "", 503
	}
	if op == "cancel" {
		h.cancel(h.jobs[id])
		return id, 202
	}
	if q.Action != "" {
		if q.Retry {
			s, err = h.service.Retry(h.ctx, id, s.Revision, q.Action)
		} else {
			s, err = h.service.Confirm(h.ctx, id, s.Revision, q.Action, q.Result)
		}
		if err != nil {
			_, _ = h.db.ExecContext(h.ctx, "DELETE FROM host_requests WHERE request_id=?", q.ID)
			return "", 409
		}
	}
	h.launch(s)
	return s.ID, 202
}

func (h *Host) canAdvance(ctx context.Context, s session.Session, q request, op string) int {
	d, err := h.service.Workflow(ctx, s.ID)
	if err != nil || h.validate(d) != nil || h.edit.validate(h.dir, d) != nil {
		return 503
	}
	if q.Action != "" {
		if s.Status != "pending_confirmation" || *q.Revision != s.Revision {
			return 409
		}
		if !q.Retry && strings.HasPrefix(q.Action, "agent:") {
			var text string
			if json.Unmarshal(q.Result, &text) != nil || workflow.ParseClarification(text) != nil {
				return 409
			}
			for _, node := range d.Nodes {
				if d.SchemaVersion == workflow.GeneratedPlanSchemaVersion && node.Kind == workflow.KindSplit && q.Action == "agent:0:"+node.ID {
					if _, err := workflow.ParsePlan([]byte(text)); err != nil {
						return 409
					}
				}
			}
		}
	} else if s.Status != "paused" && !(op == "resume" && s.Status == "ready") {
		return 409
	}
	if !h.available(ctx) {
		return 503
	}
	return 0
}

func (h *Host) available(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return h.connect().Available(ctx)
}
