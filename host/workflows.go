package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"jig/core"
	"jig/session"
	"jig/workflow"
)

type workflowItem struct {
	Version string `json:"workflow_id"`
	Label   string `json:"label"`
}

func (h *Host) permitted(data []byte) (workflow.Definition, bool) {
	d, err := workflow.Parse(data)
	return d, err == nil && h.validate(d) == nil && h.edit.validate(h.dir, d) == nil
}

func (h *Host) definition(ctx context.Context, version string) (json.RawMessage, bool) {
	var data []byte
	if h.db.QueryRowContext(ctx, "SELECT definition FROM workflow_snapshots WHERE version=?", version).Scan(&data) != nil {
		return nil, false
	}
	d, ok := h.permitted(data)
	return data, ok && d.Version == version
}

func (h *Host) workflows(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("workspace_id") != h.id || !h.bound() {
		reject(w, 403)
		return
	}
	if r.Method == "GET" {
		if version := r.URL.Query().Get("workflow_id"); version != "" {
			data, ok := h.definition(r.Context(), version)
			if !ok {
				reject(w, 409)
				return
			}
			reply(w, 200, data)
			return
		}
		h.listWorkflows(w, r)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		reject(w, 400)
		return
	}
	if _, ok := h.permitted(data); !ok {
		reject(w, 400)
		return
	}
	var pub core.Publication
	if r.URL.Path == "/v1/workflows/publish" {
		pub, err = h.service.PublishWorkflow(r.Context(), data)
	} else {
		pub, err = core.ValidateWorkflow(r.Context(), data)
	}
	if err != nil {
		status := 503
		if errors.Is(err, session.ErrInvalid) {
			status = 400
		}
		reject(w, status)
		return
	}
	reply(w, 200, pub)
}

func (h *Host) listWorkflows(w http.ResponseWriter, r *http.Request) {
	rows, err := h.db.QueryContext(r.Context(), "SELECT version,definition FROM workflow_snapshots ORDER BY rowid DESC")
	if err != nil {
		reject(w, 503)
		return
	}
	defer rows.Close()
	items := []workflowItem{}
	for rows.Next() {
		var version string
		var data []byte
		if rows.Scan(&version, &data) != nil {
			reject(w, 503)
			return
		}
		d, ok := h.permitted(data)
		if !ok || version != d.Version {
			continue
		}
		label := strings.Join(d.Steps, " → ")
		if label == "" {
			label = d.Start
		}
		items = append(items, workflowItem{version, label})
	}
	if rows.Err() != nil {
		reject(w, 503)
		return
	}
	reply(w, 200, map[string]any{"workflows": items})
}
