package tui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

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

func TestWorkflowFieldEditingPreservesUnknownJSONFields(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "examples", "model-two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	root["future_extension"] = json.RawMessage(`{"retained":[1,"two"]}`)
	var nodes []json.RawMessage
	if err := json.Unmarshal(root["nodes"], &nodes); err != nil {
		t.Fatal(err)
	}
	for index, rawNode := range nodes {
		var node map[string]json.RawMessage
		if err := json.Unmarshal(rawNode, &node); err != nil {
			t.Fatal(err)
		}
		var id string
		_ = json.Unmarshal(node["id"], &id)
		if id == "inspect" {
			node["future_node_option"] = json.RawMessage(`{"preserve":true}`)
			nodes[index], err = json.Marshal(node)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	root["nodes"], err = json.Marshal(nodes)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.MarshalIndent(root, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	m := model{ctx: context.Background(), input: textinputModelForTest()}
	m.setWorkflowDraft(raw, "fixture")
	for _, command := range []string{
		`/workflow set model.model "updated-model"`,
		`/workflow set model.base_url "https://models.example/v1"`,
		`/workflow set model.timeout_ms 45000`,
		`/workflow set model.api_key_env "JIG_TEST_KEY"`,
		`/workflow set nodes.inspect.prompt "Read the source and keep this unknown data."`,
	} {
		m.submit(command)
	}
	var edited map[string]any
	if err := json.Unmarshal(m.workflowDraft, &edited); err != nil {
		t.Fatal(err)
	}
	modelValue := edited["model"].(map[string]any)
	if modelValue["model"] != "updated-model" || modelValue["base_url"] != "https://models.example/v1" || modelValue["timeout_ms"] != float64(45000) || modelValue["api_key_env"] != "JIG_TEST_KEY" {
		t.Fatalf("model fields were not edited: %#v", modelValue)
	}
	if _, ok := edited["future_extension"]; !ok {
		t.Fatal("unknown top-level field was dropped")
	}
	var generic map[string]any
	if err := json.Unmarshal(m.workflowDraft, &generic); err != nil {
		t.Fatal(err)
	}
	for _, item := range generic["nodes"].([]any) {
		node := item.(map[string]any)
		if node["id"] == "inspect" {
			if node["prompt"] != "Read the source and keep this unknown data." || node["future_node_option"].(map[string]any)["preserve"] != true {
				t.Fatalf("node prompt or unknown field was lost: %#v", node)
			}
		}
	}
	if !m.workflowDraftDirty {
		t.Fatal("field edits were not marked as unsaved")
	}
	before := append([]byte(nil), m.workflowDraft...)
	m.submit(`/workflow set model.timeout_ms "not a number"`)
	if string(before) != string(m.workflowDraft) {
		t.Fatal("invalid field value changed the draft")
	}
}

func TestWorkflowNodePromptEditingSupportsDottedNodeIDs(t *testing.T) {
	path, value, err := workflowSetArguments(`/workflow set nodes.agent.phase.with.dots.prompt "Updated prompt."`)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"future_extension":{"keep":true},"nodes":[{"id":"agent.phase.with.dots","prompt":"Original prompt.","future_node_option":"keep"}]}`)
	updated, err := editWorkflowJSON(raw, path, value)
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		FutureExtension map[string]bool `json:"future_extension"`
		Nodes           []struct {
			ID               string `json:"id"`
			Prompt           string `json:"prompt"`
			FutureNodeOption string `json:"future_node_option"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(updated, &root); err != nil {
		t.Fatal(err)
	}
	if len(root.Nodes) != 1 || root.Nodes[0].ID != "agent.phase.with.dots" || root.Nodes[0].Prompt != "Updated prompt." || root.Nodes[0].FutureNodeOption != "keep" || !root.FutureExtension["keep"] {
		t.Fatalf("dotted node edit did not preserve the target and unknown fields: %+v", root)
	}
}

func TestWorkflowDraftSaveDoesNotOverwriteAndClearsDirtyState(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "original.json")
	if err := os.WriteFile(source, []byte("original source"), 0o600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "saved draft.json")
	m := model{ctx: context.Background(), input: textinputModelForTest(), workflowModel: workflowModel{workflowDraft: raw, workflowDraftSource: source, workflowDraftDirty: true}}
	save := m.submit("/workflow save " + strconv.Quote(destination))
	updated, _ := m.Update(save())
	m = *updated.(*model)
	got, err := os.ReadFile(destination)
	if err != nil || string(got) != string(raw) {
		t.Fatalf("saved draft = %q, err = %v", got, err)
	}
	if m.workflowDraftDirty || m.workflowDraftSource != destination {
		t.Fatalf("saved draft state is dirty or points to old source: dirty=%t source=%q", m.workflowDraftDirty, m.workflowDraftSource)
	}
	save = m.submit("/workflow save " + strconv.Quote(source))
	updated, _ = m.Update(save())
	m = *updated.(*model)
	if sourceContents, err := os.ReadFile(source); err != nil || string(sourceContents) != "original source" {
		t.Fatalf("save overwrote source: content=%q err=%v", sourceContents, err)
	}
	if string(m.workflowDraft) != string(raw) || !strings.Contains(m.status, "未覆盖") {
		t.Fatalf("failed save did not preserve draft or explain no overwrite: %q", m.status)
	}
}

func TestWorkflowEditorCloseRefreshesActiveWithoutReplacingDraft(t *testing.T) {
	oldRaw, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	newRaw, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	oldActive, err := workflow.Parse(oldRaw)
	if err != nil {
		t.Fatal(err)
	}
	newActive, err := workflow.Parse(newRaw)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	manager := &workflowManagerTestBackend{testBackend: &testBackend{}, active: oldActive}
	openErr := errors.New("no graphical browser")
	startCalls, openedURL := 0, ""
	m := model{
		ctx: context.Background(), backend: manager, input: textinputModelForTest(),
		page: pageWorkflow, state: sessionForWorkflowTest("session-a", "pinned-version"),

		editorOptions: RunOptions{
			StartEditor: func(context.Context) (EditorHandle, error) {
				startCalls++
				return EditorHandle{URL: "http://127.0.0.1:43121", Done: done}, nil
			},
			OpenBrowser: func(url string) error { openedURL = url; return openErr },
		}, workflowModel: workflowModel{activeWorkflow: oldActive, activeWorkflowLoaded: true,
			workflowDraft: []byte("uncommitted draft"), workflowDraftDirty: true},
	}
	start := m.submit("/workflow editor")
	if startCalls != 0 || start == nil {
		t.Fatal("editor startup was not deferred to the TUI command")
	}
	started := start().(editorStartMsg)
	updated, wait := m.Update(started)
	m = *updated.(*model)
	if startCalls != 1 || openedURL != "http://127.0.0.1:43121" || !strings.Contains(m.status, openedURL) || !strings.Contains(m.status, openErr.Error()) {
		t.Fatalf("browser failure did not leave a manual URL: starts=%d url=%q status=%q", startCalls, openedURL, m.status)
	}
	manager.active = newActive
	done <- nil
	close(done)
	closed := wait().(editorDoneMsg)
	updated, refresh := m.Update(closed)
	m = *updated.(*model)
	if refresh == nil {
		t.Fatal("editor close did not refresh the active workflow")
	}
	updated, _ = m.Update(refresh())
	m = *updated.(*model)
	if !m.activeWorkflowLoaded || m.activeWorkflow.Version != newActive.Version {
		t.Fatalf("active workflow was not refreshed after editor close: %+v", m.activeWorkflow)
	}
	if string(m.workflowDraft) != "uncommitted draft" || !m.workflowDraftDirty || m.state.WorkflowVersion != "pinned-version" {
		t.Fatalf("editor return replaced draft or session snapshot: draft=%q dirty=%t bound=%q", m.workflowDraft, m.workflowDraftDirty, m.state.WorkflowVersion)
	}
}

func TestExternalWorkflowEditorRequiresSameStoreConfirmationAndRefreshesOnReturn(t *testing.T) {
	oldRaw, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	newRaw, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	oldActive, _ := workflow.Parse(oldRaw)
	newActive, _ := workflow.Parse(newRaw)
	manager := &workflowManagerTestBackend{testBackend: &testBackend{}, active: newActive}
	openCalls := 0
	m := model{
		ctx: context.Background(), backend: manager, input: textinputModelForTest(),
		page: pageWorkflow, state: sessionForWorkflowTest("session-a", "pinned-version"),

		editorOptions: RunOptions{EditorURL: "https://127.0.0.1:44121/", OpenBrowser: func(url string) error {
			openCalls++
			if url != "https://127.0.0.1:44121" {
				t.Fatalf("opened URL=%q", url)
			}
			return nil
		}}, workflowModel: workflowModel{activeWorkflow: oldActive, activeWorkflowLoaded: true,
			workflowDraft: []byte("current draft"), workflowDraftDirty: true},
	}
	if cmd := m.submit("/workflow editor"); cmd != nil || openCalls != 0 || !m.workflowEditorConfirmURL {
		t.Fatal("external editor opened before same-store confirmation")
	}
	opened := m.submit("/workflow editor confirm same-store")
	updated, _ := m.Update(opened())
	m = *updated.(*model)
	if openCalls != 1 || !m.workflowRemoteEditorOpen || !strings.Contains(m.status, "返回运行 /workflow editor returned") {
		t.Fatalf("external editor connection was not confirmed or explained: calls=%d status=%q", openCalls, m.status)
	}
	returned := m.submit("/workflow editor returned")
	updated, _ = m.Update(returned())
	m = *updated.(*model)
	if m.activeWorkflow.Version != newActive.Version || string(m.workflowDraft) != "current draft" || m.state.WorkflowVersion != "pinned-version" {
		t.Fatalf("return did not refresh active while preserving draft and session binding: active=%q draft=%q bound=%q", m.activeWorkflow.Version, m.workflowDraft, m.state.WorkflowVersion)
	}
	if !strings.Contains(m.status, "TUI 草稿保留") {
		t.Fatalf("return status omitted draft preservation: %q", m.status)
	}
}

func TestEditorURLRequiresAValidLoopbackOrigin(t *testing.T) {
	for _, test := range []struct {
		value string
		valid bool
	}{
		{value: "http://127.0.0.1:4312", valid: true},
		{value: "https://localhost:4312/", valid: true},
		{value: "https://192.0.2.12:4312"},
		{value: "http://user:secret@127.0.0.1:4312"},
		{value: "http://127.0.0.1:4312/editor"},
		{value: "http://127.0.0.1:4312?"},
		{value: "http://127.0.0.1:4312#"},
		{value: "http://127.0.0.1:4312/?token=secret"},
	} {
		got, err := validateEditorURL(test.value)
		if test.valid && (err != nil || got == "") {
			t.Errorf("validateEditorURL(%q) = %q, %v", test.value, got, err)
		}
		if !test.valid && err == nil {
			t.Errorf("validateEditorURL(%q) unexpectedly succeeded as %q", test.value, got)
		}
	}
}

func TestWorkflowExitRequiresConfirmationForUnsavedDraft(t *testing.T) {
	m := model{input: textinputModelForTest(), workflowModel: workflowModel{workflowDraftDirty: true}}
	updated, firstCmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m = *updated.(*model)
	if !m.exitPending || !strings.Contains(m.status, "未保存修改") {
		t.Fatalf("first exit did not warn about draft: pending=%t status=%q", m.exitPending, m.status)
	}
	if firstCmd != nil {
		if _, quits := firstCmd().(tea.QuitMsg); quits {
			t.Fatal("first Ctrl+C unexpectedly quit the TUI")
		}
	}
	_, secondCmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if secondCmd == nil {
		t.Fatal("second Ctrl+C did not confirm exit")
	}
	if _, quits := secondCmd().(tea.QuitMsg); !quits {
		t.Fatal("second Ctrl+C did not return tea.Quit")
	}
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

type sessionWorkflowTestBackend struct {
	*workflowManagerTestBackend
	pinned workflow.Definition
}

func (b *sessionWorkflowTestBackend) Workflow(context.Context, string) (workflow.Definition, error) {
	return b.pinned, nil
}

func TestWorkflowCanCopyActiveAndSessionSnapshotsIntoDrafts(t *testing.T) {
	activeRaw, err := os.ReadFile(filepath.Join("..", "examples", "two-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	pinnedRaw, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	active, err := workflow.Parse(activeRaw)
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := workflow.Parse(pinnedRaw)
	if err != nil {
		t.Fatal(err)
	}
	backend := &sessionWorkflowTestBackend{
		workflowManagerTestBackend: &workflowManagerTestBackend{testBackend: &testBackend{}, active: active},
		pinned:                     pinned,
	}
	m := model{
		ctx: context.Background(), backend: backend, input: textinputModelForTest(),
		state:      sessionForWorkflowTest("session-pinned", pinned.Version),
		definition: pinned, workflowModel: workflowModel{activeWorkflow: active, activeWorkflowLoaded: true},
	}

	m.copyWorkflowToDraft("active")
	activeDraft, err := workflow.Parse(m.workflowDraft)
	if err != nil || activeDraft.Version != active.Version || m.workflowDraftSource != "当前活跃工作流" || !m.workflowDraftDirty {
		t.Fatalf("active workflow copy draft=%+v source=%q dirty=%t err=%v", activeDraft, m.workflowDraftSource, m.workflowDraftDirty, err)
	}
	m.copyWorkflowToDraft("session")
	pinnedDraft, err := workflow.Parse(m.workflowDraft)
	if err != nil || pinnedDraft.Version != pinned.Version || m.workflowDraftSource != "当前会话绑定工作流" || !m.workflowDraftDirty {
		t.Fatalf("session workflow copy draft=%+v source=%q dirty=%t err=%v", pinnedDraft, m.workflowDraftSource, m.workflowDraftDirty, err)
	}
	before := append([]byte(nil), m.workflowDraft...)
	m.copyWorkflowToDraft("unsupported")
	if string(m.workflowDraft) != string(before) || !strings.Contains(m.status, "用法") {
		t.Fatalf("invalid copy selector changed the draft or omitted guidance: status=%q", m.status)
	}
	m.activeWorkflowLoaded = false
	m.copyWorkflowToDraft("active")
	if string(m.workflowDraft) != string(before) || !strings.Contains(m.status, "先运行 /workflow refresh") {
		t.Fatalf("copy without active workflow changed the draft: status=%q", m.status)
	}
	m.state.ID = ""
	m.copyWorkflowToDraft("session")
	if string(m.workflowDraft) != string(before) || !strings.Contains(m.status, "没有可复制") {
		t.Fatalf("copy without session changed the draft: status=%q", m.status)
	}
}

func TestWorkflowPathArgumentAndFailedPublishRefreshBranches(t *testing.T) {
	for _, test := range []struct {
		name string
		text string
		want string
		fail bool
	}{
		{name: "quoted path with spaces", text: `"/tmp/work flow.json"`, want: "/tmp/work flow.json"},
		{name: "single quoted path", text: "'draft.json'", want: "draft.json"},
		{name: "plain path", text: "draft.json", want: "draft.json"},
		{name: "missing path", fail: true},
		{name: "malformed quoted path", text: `"draft.json`, fail: true},
		{name: "newline path", text: "draft.json\nother.json", fail: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := workflowPathArgument(test.text)
			if test.fail && err == nil {
				t.Fatalf("workflowPathArgument(%q) unexpectedly succeeded as %q", test.text, got)
			}
			if !test.fail && (err != nil || got != test.want) {
				t.Fatalf("workflowPathArgument(%q) = %q, %v; want %q", test.text, got, err, test.want)
			}
		})
	}

	raw, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	definition, err := workflow.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	manager := &workflowManagerTestBackend{
		testBackend: &testBackend{}, active: definition,
		validation: core.Publication{Version: definition.Version, Status: "validated"},
		publishErr: errors.New("publish response lost"), activeErr: errors.New("active route unavailable"),
	}
	m := model{
		ctx: context.Background(), backend: manager, input: textinputModelForTest(),
		state: sessionForWorkflowTest("session-pinned", "pinned-version"), workflowModel: workflowModel{workflowDraft: raw, workflowDraftVersion: definition.Version,
			workflowValidatedVersion: definition.Version, workflowDraftDirty: true},
	}
	cmd := m.runWorkflowOperation("publish")
	if cmd == nil {
		t.Fatal("publish command was not started")
	}
	updated, _ := m.Update(cmd())
	m = *updated.(*model)
	if manager.publishCalls != 1 || manager.activeCalls != 1 || !m.workflowDraftDirty || !strings.Contains(m.status, "活跃版本读取也失败") {
		t.Fatalf("failed publication was not reconciled safely: calls=%d/%d dirty=%t status=%q", manager.publishCalls, manager.activeCalls, m.workflowDraftDirty, m.status)
	}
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
		page:  pageWorkflow,
		state: sessionForWorkflowTest("session-a", definition.Version),

		definition: definition, status: "活跃工作流已刷新", width: 48, height: 12,
		input: textinputModelForTest(), workflowModel: workflowModel{activeWorkflow: definition, activeWorkflowLoaded: true},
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
