// Package host owns one workspace and dispatches journaled work via Crush.
package host

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"jig/core"
	"jig/session"
	"jig/workflow"
)

type remote interface {
	Available(context.Context) bool
	Inspect(context.Context, string, string) string
	Prepare(context.Context, string) (string, string, error)
	Run(context.Context, string, string, string, string) (string, error)
	Cancel(context.Context, string, string) error
}
type remoteRun struct{ workspace, session, run string }
type job struct {
	child     *activeChild
	prompt    *prompt
	client    remote
	target    remoteRun
	stop      context.CancelFunc
	cancelled bool
}

type Host struct {
	interactive bool
	edit        editPolicy
	writeMu     sync.Mutex
	policy
	id, version string
	service     *core.Service
	db          *sql.DB
	lock        *os.File
	connect     func() remote
	ctx         context.Context
	stop        context.CancelFunc
	mu          sync.Mutex
	jobs        map[string]*job
	wg          sync.WaitGroup
}

func open(ctx context.Context, dir, state string, definition []byte, allow [][]string, connect func() remote) (*Host, error) {
	return openEdited(ctx, dir, state, definition, allow, connect, editPolicy{})
}
func openEdited(ctx context.Context, dir, state string, definition []byte, allow [][]string, connect func() remote, edit editPolicy) (*Host, error) {
	return openMode(ctx, dir, state, definition, allow, connect, edit, false)
}
func openMode(ctx context.Context, dir, state string, definition []byte, allow [][]string, connect func() remote, edit editPolicy, interactive bool) (*Host, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, errBinding
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, errBinding
	}
	binding, err := identity(dir)
	if err != nil {
		return nil, err
	}
	state, err = filepath.Abs(state)
	if err != nil {
		return nil, errBinding
	}
	if real, e := filepath.EvalSymlinks(state); e != nil || real != state {
		return nil, errBinding
	}
	if rel, e := filepath.Rel(dir, state); e != nil || filepath.IsLocal(rel) {
		return nil, errBinding
	}
	lock, err := lockState(state)
	if err != nil {
		return nil, err
	}
	root, stop := context.WithCancel(ctx)
	h := &Host{edit: edit, policy: policy{dir: dir, binding: binding}, id: fmt.Sprintf("%x", sha256.Sum256([]byte(binding))), connect: connect, lock: lock, ctx: root, stop: stop, jobs: make(map[string]*job)}
	for _, row := range allow {
		h.allow = append(h.allow, slices.Clone(row))
	}
	ready := false
	defer func() {
		if !ready {
			h.Close()
		}
	}()
	d, err := workflow.Parse(definition)
	if err != nil || h.validate(d) != nil || edit.validate(dir, d) != nil {
		return nil, errDenied
	}
	path := filepath.Join(state, "sessions.db")
	if fi, e := os.Lstat(path); e == nil && !fi.Mode().IsRegular() {
		return nil, errBinding
	}
	if edit.file != "" {
		binding += fmt.Sprintf("\x00edit:%q:%q", edit.file, edit.writer)
	}
	h.interactive = interactive
	if interactive {
		binding += "\x00interactive"
	}
	h.service, err = core.OpenHosted(ctx, path, core.HostOptions{Binding: binding, Agent: h.agent, Command: h.execute})
	if err != nil {
		return nil, err
	}
	h.db, err = openLedger(ctx, path)
	if err != nil {
		return nil, err
	}
	pub, err := h.service.PublishWorkflow(ctx, definition)
	if err != nil {
		return nil, err
	}
	h.version = pub.Version
	ready = true
	return h, nil
}

func (h *Host) Close() error {
	h.stop()
	h.wg.Wait()
	var err error
	if h.db != nil {
		err = h.db.Close()
	}
	if h.service != nil {
		err = errors.Join(err, h.service.Close())
	}
	return errors.Join(err, h.lock.Close())
}

func (h *Host) agent(ctx context.Context, in workflow.AgentInput) (string, error) {
	c, ok := core.ExternalCallFrom(ctx)
	if !ok || c.Session.WorkDir != h.dir || !h.bound() {
		return "", errBinding
	}
	body, err := json.Marshal([]any{in.Plan, in.Messages, in.TestResult})
	if err != nil {
		return "", err
	}
	prompt := fmt.Sprintf("NODE=%s\nSTEP=%d\n%s\n%s\n%s", in.NodeID, in.Step, in.StepTitle, in.Prompt, body)
	generatedPlan := in.Kind == workflow.KindSplit && in.Step == 0
	if generatedPlan {
		prompt += `
Return only JSON in the form {"steps":[{"id":"step-1","title":"Task"}]} with unique step IDs and nonempty titles.`
	}
	source, prompt, err := h.sourcePrompt(in.NodeID, prompt)
	if err != nil {
		return "", err
	}
	if h.interactive {
		prompt += "\nIf user input is essential, you may instead return only {\"jig_clarification\":\"question\"} once."
	}
	h.progress(ctx, c.Session.ID, in.Step, in.NodeID)
	return h.runNode(ctx, c, in, source, prompt, generatedPlan, true)
}
func (h *Host) runNode(ctx context.Context, c core.ExternalCall, in workflow.AgentInput, source snapshot, prompt string, generatedPlan, mayAsk bool) (string, error) {
	client := h.connect()
	ctx, stop := context.WithTimeout(ctx, 10*time.Minute)
	defer stop()
	ws, sid, err := client.Prepare(ctx, h.dir)
	if err != nil || ws == "" || sid == "" || !h.bound() {
		return "", errDenied
	}
	target := remoteRun{ws, sid, "jig-text-v1-" + uuid.NewString()}
	if err = h.record(ctx, c, target); err != nil {
		return "", err
	}
	h.mu.Lock()
	j := h.jobs[c.Session.ID]
	if j == nil || j.cancelled {
		h.mu.Unlock()
		return "", context.Canceled
	}
	j.target, j.stop, j.client = target, stop, client
	if h.interactive && in.Kind == workflow.KindAgent {
		j.child = &activeChild{ID: childID(target.run), Step: in.Step, Node: taskPreview(in.NodeID), Task: taskPreview(in.StepTitle)}
	}
	h.mu.Unlock()
	text, err := client.Run(ctx, ws, sid, target.run, prompt)
	h.mu.Lock()
	j.target, j.stop, j.client, j.child = remoteRun{}, nil, nil, nil
	cancelled := j.cancelled
	h.mu.Unlock()
	h.collect(client, target)
	if cancelled {
		return "", context.Canceled
	}
	if q := workflow.ParseClarification(text); err == nil && q != nil {
		if !mayAsk || !h.interactive {
			return "", errDenied
		}
		a, e := h.ask(ctx, c.Session.ID, "question", q.Question)
		if e != nil {
			return "", e
		}
		data, _ := json.Marshal(map[string]string{"question": q.Question, "answer": a})
		return h.runNode(ctx, c, in, source, prompt+"\nClarification: "+string(data), generatedPlan, false)
	}
	if generatedPlan && err == nil {
		if _, err := workflow.ParsePlan([]byte(text)); err != nil {
			return "", core.ErrInvalidPlan
		}
	}
	if err == nil && h.edit.file != "" && in.NodeID == h.edit.writer {
		return h.apply(ctx, source, text)
	}
	return text, err
}

func (h *Host) launch(s session.Session) {
	h.jobs[s.ID] = &job{}
	h.wg.Go(func() {
		defer func() { h.mu.Lock(); delete(h.jobs, s.ID); h.mu.Unlock() }()
		// The core commits unknown outcomes as pending. A process exit instead
		// leaves the intent to be reconciled by the next explicit resume.
		_, err := h.service.Advance(h.ctx, s.ID, s.Revision)
		if errors.Is(err, session.ErrPending) {
			h.inspectPending(s.ID)
		}
	})
}

func (h *Host) cancel(j *job) {
	j.cancelled = true
	j.stop()
	if j.client == nil {
		j.prompt = nil
		return
	}
	target, client := j.target, j.client
	h.wg.Go(func() {
		ctx, stop := context.WithTimeout(h.ctx, 5*time.Second)
		defer stop()
		_ = client.Cancel(ctx, target.workspace, target.session)
	})
}
