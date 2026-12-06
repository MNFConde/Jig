package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"jig/core"
	"jig/session"
	"jig/workflow"
)

type workflowManagerTestBackend struct {
	*testBackend
	active          workflow.Definition
	activeErr       error
	validation      core.Publication
	validationErr   error
	publishErr      error
	activeCalls     int
	validationCalls int
	publishCalls    int
	lastDefinition  []byte
}

func (b *workflowManagerTestBackend) ActiveWorkflow(context.Context) (workflow.Definition, error) {
	b.activeCalls++
	return b.active, b.activeErr
}

func (b *workflowManagerTestBackend) ValidateWorkflow(_ context.Context, raw []byte) (core.Publication, error) {
	b.validationCalls++
	b.lastDefinition = append([]byte(nil), raw...)
	return b.validation, b.validationErr
}

func (b *workflowManagerTestBackend) PublishWorkflow(_ context.Context, raw []byte) (core.Publication, error) {
	b.publishCalls++
	b.lastDefinition = append([]byte(nil), raw...)
	return core.Publication{Version: b.validation.Version, Status: "published"}, b.publishErr
}

func TestWorkflowPageSeparatesActiveAndSessionBoundVersions(t *testing.T) {
	activeRaw, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	sessionRaw, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	active, err := workflow.Parse(activeRaw)
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := workflow.Parse(sessionRaw)
	if err != nil {
		t.Fatal(err)
	}
	backend := &workflowManagerTestBackend{testBackend: &testBackend{}, active: active}
	m := model{
		ctx: context.Background(), backend: backend,
		state:      sessionForWorkflowTest("session-current", "pinned-session-version"),
		definition: pinned, input: textinputModelForTest(),
	}
	cmd := m.openWorkflow()
	updated, _ := m.Update(cmd())
	m = *updated.(*model)
	if !m.activeWorkflowLoaded || m.activeWorkflow.Version != active.Version {
		t.Fatalf("active workflow was not loaded: %+v", m.activeWorkflow)
	}
	content := strings.Join(m.pageContent(), "\n")
	if !strings.Contains(content, shortVersion(active.Version)) || !strings.Contains(content, shortVersion("pinned-session-version")) {
		t.Fatalf("workflow page does not distinguish active and pinned versions: %s", content)
	}
	body := strings.Join(m.workflowLogLines(), "\n")
	if !strings.Contains(body, "First change") || !strings.Contains(body, "Plan the request") {
		t.Fatalf("workflow page does not show both definitions: %s", body)
	}
}

func TestWorkflowPageKeepsActionsVisibleInShortTerminal(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	definition, err := workflow.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	m := model{
		page:           pageWorkflow,
		state:          sessionForWorkflowTest("session-a", definition.Version),
		activeWorkflow: definition, activeWorkflowLoaded: true,
		definition: definition, status: "活跃工作流已刷新", width: 48, height: 12,
		input: textinputModelForTest(),
	}
	m.syncViewport()
	view := m.View()
	if rows := len(strings.Split(view, "\n")); rows > 12 {
		t.Fatalf("workflow page uses %d rows in a 12-row terminal: %s", rows, view)
	}
	for _, action := range []string{"/workflow load PATH", "/workflow validate", "/workflow publish"} {
		if !strings.Contains(view, action) {
			t.Errorf("short workflow page hides %q: %s", action, view)
		}
	}
}

func TestWorkflowDraftSurvivesValidationAndLostPublishResponse(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	definition, err := workflow.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	backend := &workflowManagerTestBackend{
		testBackend:   &testBackend{},
		active:        definition,
		validationErr: errors.New("core rejected this draft"),
	}
	inputPath := filepath.Join(t.TempDir(), "workflow draft.json")
	if err := os.WriteFile(inputPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	m := model{ctx: context.Background(), backend: backend, input: textinputModelForTest()}
	load := m.submit("/workflow load " + strconv.Quote(inputPath))
	updated, _ := m.Update(load())
	m = *updated.(*model)
	if string(m.workflowDraft) != string(raw) || m.workflowDraftSource != inputPath {
		t.Fatal("load did not preserve the original client file as the draft")
	}
	validate := m.submit("/workflow validate")
	updated, _ = m.Update(validate())
	m = *updated.(*model)
	if string(m.workflowDraft) != string(raw) || m.workflowDiagnostic == "" || backend.active.Version != definition.Version {
		t.Fatalf("failed validation changed or lost state: draft=%t diagnostic=%q active=%s", string(m.workflowDraft) == string(raw), m.workflowDiagnostic, backend.active.Version)
	}
	if backend.validationCalls != 1 {
		t.Fatalf("validation calls = %d, want 1", backend.validationCalls)
	}

	backend.validationErr = nil
	backend.validation = core.Publication{Version: definition.Version, Status: "validated"}
	validate = m.submit("/workflow validate")
	updated, _ = m.Update(validate())
	m = *updated.(*model)
	if m.workflowValidatedVersion != definition.Version || m.workflowDiagnostic != "" {
		t.Fatalf("validation result was not recorded: validated=%q diagnostic=%q", m.workflowValidatedVersion, m.workflowDiagnostic)
	}

	backend.publishErr = errors.New("response connection reset")
	backend.active = definition // the server committed, but its response was lost
	publish := m.submit("/workflow publish")
	updated, _ = m.Update(publish())
	m = *updated.(*model)
	if string(m.workflowDraft) != string(raw) || backend.publishCalls != 1 {
		t.Fatalf("publish error retried or discarded draft: calls=%d draft=%t", backend.publishCalls, string(m.workflowDraft) == string(raw))
	}
	if !strings.Contains(m.status, "发布请求未确认") || !strings.Contains(m.status, shortVersion(definition.Version)) {
		t.Fatalf("lost publish response was not reconciled against active version: %q", m.status)
	}
}

func sessionForWorkflowTest(id, version string) session.Session {
	return session.Session{ID: id, WorkflowVersion: version, Status: "paused"}
}
