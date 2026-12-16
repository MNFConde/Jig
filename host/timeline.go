package host

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/google/uuid"

	"jig/session"
	"jig/workflow"
)

const timelineLimit = 16

type timelineEntry struct {
	ChildID string `json:"child_id,omitempty"`
	Seq     int64  `json:"seq"`
	Kind    string `json:"kind"`
	Step    int    `json:"step"`
	Node    string `json:"node,omitempty"`
	Task    string `json:"task,omitempty"`
	Reply   string `json:"reply,omitempty"`
	File    string `json:"file,omitempty"`
	Check   string `json:"check,omitempty"`
}

// The random start request is a read capability, never a session selector
// obtained from the workspace index. A later /continue receipt is not enough.
func (h *Host) ownsTimeline(ctx context.Context, id, start string) bool {
	key, err := uuid.Parse(start)
	if err != nil || key.Version() != 4 || key.String() != start {
		return false
	}
	var got []byte
	var version string
	err = h.db.QueryRowContext(ctx, `SELECT r.fingerprint,s.workflow_version
 FROM host_requests r JOIN sessions s USING(session_id)
 WHERE r.session_id=? AND r.request_id=? AND s.work_dir=?`, id, start, h.dir).Scan(&got, &version)
	if err != nil {
		return false
	}
	task, err := h.task(ctx, id)
	if err != nil {
		return false
	}
	want := request{ID: start, Workspace: h.id, Workflow: version, Selected: true, Task: task}.fingerprint("start", "")
	return bytes.Equal(got, want[:])
}

func (h *Host) timeline(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Workspace string `json:"workspace_id"`
		Start     string `json:"start_id"`
		After     int64  `json:"after"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || q.After < 0 {
		reject(w, 400)
		return
	}
	id := r.PathValue("id")
	if !h.interactive || q.Workspace != h.id || !h.bound() || !h.ownsTimeline(r.Context(), id, q.Start) {
		reject(w, 403)
		return
	}
	s, events, _, err := h.service.ReadEventPage(r.Context(), id, q.After, timelineLimit+1)
	if err != nil || s.WorkDir != h.dir {
		reject(w, 503)
		return
	}
	entries := make([]timelineEntry, 0, len(events))
	cursor := q.After
	for _, e := range events[:min(len(events), timelineLimit)] {
		cursor = e.Seq
		if entry, ok := h.projectEvent(e); ok {
			if entry.Kind == "agent" {
				entry.ChildID, err = h.completedChild(r.Context(), e)
				if err != nil {
					reject(w, 503)
					return
				}
				if entry.ChildID == "" {
					entry.Kind = "result"
				}
			}
			entries = append(entries, entry)
		}
	}
	reply(w, 200, map[string]any{"session_id": id, "cursor": cursor, "more": len(events) > timelineLimit, "events": entries})
}

// Never serialize execution prompts, raw command output or diagnostic details.
// Each committed phase represents an isolated agent node, not a synthetic
// transcript of the ordinary chat. Unknown records are deliberately skipped.
func (h *Host) projectEvent(e session.Event) (timelineEntry, bool) {
	item := timelineEntry{Seq: e.Seq, Step: e.Step, Node: taskPreview(e.NodeID), Kind: e.Type}
	switch e.Type {
	case "pending_confirmation", "failed":
		return item, true
	case "phase", "command":
		var data struct {
			Title  string                  `json:"step_title"`
			Reply  string                  `json:"agent_response"`
			Result *workflow.CommandResult `json:"result"`
		}
		if json.Unmarshal(e.Data, &data) != nil {
			return timelineEntry{}, false
		}
		item.Task = taskPreview(data.Title)
		if e.Type == "command" {
			if data.Result == nil {
				return timelineEntry{}, false
			}
			item.Check = checkSummary(*data.Result)
			return item, true
		}
		item.Kind = "agent"
		if h.edit.file != "" && e.NodeID == h.edit.writer {
			if data.Reply != "Source replaced" && data.Reply != "Source unchanged" {
				return timelineEntry{}, false
			}
			item.File = h.edit.file
			item.Check = data.Reply
			return item, true
		}
		item.Reply = replyPreview(data.Reply)
		return item, true
	default:
		return timelineEntry{}, false
	}
}

// Keep a full page below the 1 MiB client limit, even when JSON escaping
// expands every byte to a six-byte escape.
func replyPreview(text string) string {
	const limit = 8192
	if len(text) <= limit {
		return text
	}
	end := limit - len("…")
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "…"
}
