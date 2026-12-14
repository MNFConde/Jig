package host

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"jig/core"
	"jig/workflow"
)

type prompt struct {
	ID    string `json:"prompt_id"`
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	reply chan string
}

// A worker owns at most one prompt. Answer and cancel compete under h.mu.
// Disconnecting the reader never cancels the worker.
func (h *Host) ask(ctx context.Context, id, kind, text string) (string, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	p := &prompt{uuid.NewString(), kind, text, make(chan string, 1)}
	h.mu.Lock()
	j := h.jobs[id]
	if !h.interactive || j == nil || j.cancelled || j.stop != nil || !h.bound() {
		h.mu.Unlock()
		return "", errDenied
	}
	j.prompt, j.stop = p, stop
	h.mu.Unlock()
	defer func() { h.mu.Lock(); j.prompt, j.stop = nil, nil; h.mu.Unlock() }()
	select {
	case a := <-p.reply:
		if kind == "approval" && a != "allow" {
			return "", errDenied
		}
		return a, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (h *Host) answer(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Workspace string `json:"workspace_id"`
		ID        string `json:"prompt_id"`
		Answer    string `json:"answer"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || strings.TrimSpace(q.Answer) == "" {
		reject(w, 400)
		return
	}
	if q.Workspace != h.id || !h.bound() {
		reject(w, 403)
		return
	}
	id := r.PathValue("id")
	h.mu.Lock()
	defer h.mu.Unlock()
	j := h.jobs[id]
	if j == nil || j.cancelled || j.prompt == nil || j.prompt.ID != q.ID {
		reject(w, 409)
		return
	}
	if j.prompt.Kind == "approval" && q.Answer != "allow" && q.Answer != "deny" {
		reject(w, 400)
		return
	}
	j.prompt.reply <- q.Answer
	j.prompt, j.stop = nil, nil
	reply(w, 202, map[string]string{"session_id": id})
}

func (h *Host) execute(ctx context.Context, dir string, node workflow.Node) (workflow.CommandResult, error) {
	if !h.interactive {
		return h.policy.execute(ctx, dir, node)
	}
	call, ok := core.ExternalCallFrom(ctx)
	if !ok || call.Session.WorkDir != h.dir {
		return workflow.CommandResult{ExitCode: -1}, errBinding
	}
	return h.runApproved(ctx, dir, node, call.Session.ID, call.Step)
}
func (h *Host) runApproved(ctx context.Context, dir string, node workflow.Node, id string, step int) (workflow.CommandResult, error) {
	argv, _ := json.Marshal(node.Argv)
	h.progress(ctx, id, step, node.ID)
	if _, err := h.ask(ctx, id, "approval", "Run once "+string(argv)); err != nil {
		h.note(ctx, id, "Command not approved")
		return workflow.CommandResult{ExitCode: -1}, err
	}
	result, err := h.policy.execute(ctx, dir, node)
	h.note(ctx, id, checkSummary(result))
	return result, err
}

// Display-only data. Never use this projection to authorize or resume work.
func (h *Host) progress(ctx context.Context, id string, step int, node string) {
	if !h.interactive {
		return
	}
	_, _ = h.db.ExecContext(ctx, `INSERT INTO host_progress VALUES(?,?,?,'')
 ON CONFLICT(session_id) DO UPDATE SET node=excluded.node,step=excluded.step`, id, step, node)
}
func (h *Host) note(ctx context.Context, id, text string) {
	if h.interactive {
		_, _ = h.db.ExecContext(ctx, "UPDATE host_progress SET note=? WHERE session_id=?", text, id)
	}
}

// Restrict verification output to known labels. Even a short line of
// arbitrary stdout or stderr can contain a credential.
func checkSummary(result workflow.CommandResult) string {
	label := strings.TrimSpace(result.Stdout)
	switch label {
	case "GREEN", "RED", "PASS", "FAIL", "verified":
		return fmt.Sprintf("exit %d %s", result.ExitCode, label)
	default:
		return fmt.Sprintf("exit %d · stdout %d B · stderr %d B (captured)", result.ExitCode, len(result.Stdout), len(result.Stderr))
	}
}
