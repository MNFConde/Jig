package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"jig/core"
	"jig/session"
	"jig/workflow"
)

type testBackend struct {
	appendErr        error
	statusID         string
	appendedID       string
	appendedRevision int64
	appendedText     string
	advancedID       string
	advancedRevision int64
	readState        session.Session
	readEvents       []session.Event
	readCursor       int64
	readCalls        int
	readErr          error
	confirmID        string
	confirmRevision  int64
	confirmAction    string
	confirmResult    []byte
	confirmErr       error
	retryID          string
	retryRevision    int64
	retryAction      string
	retryErr         error
	failureID        string
	failureResult    session.Failure
	failureErr       error
}

type failingRuntimeSettingsBackend struct {
	LocalBackend
	failNextRead bool
}

func (b *failingRuntimeSettingsBackend) RuntimeSettings(ctx context.Context) (RuntimeSettings, error) {
	if b.failNextRead {
		b.failNextRead = false
		return RuntimeSettings{}, fmt.Errorf("temporary settings read failure")
	}
	return b.LocalBackend.RuntimeSettings(ctx)
}

func (b *testBackend) Create(context.Context, string) (session.Session, error) {
	return session.Session{}, nil
}
func (b *testBackend) Status(_ context.Context, id string) (session.Session, error) {
	b.statusID = id
	return session.Session{ID: id, Status: "ready"}, nil
}
func (b *testBackend) Input(ctx context.Context, id string, revision int64, text, _ string) (session.InputResult, error) {
	state, err := b.Append(ctx, id, revision, text)
	return session.InputResult{Kind: "task", Session: state, Recovery: []string{"run"}}, err
}

func (b *testBackend) Append(_ context.Context, id string, revision int64, text string) (session.Session, error) {
	b.appendedID, b.appendedRevision, b.appendedText = id, revision, text
	return session.Session{ID: id, Revision: revision + 1, Status: "ready"}, b.appendErr
}
func (b *testBackend) Advance(_ context.Context, id string, revision int64) (session.Session, error) {
	b.advancedID, b.advancedRevision = id, revision
	return session.Session{ID: id, Revision: revision + 1, Status: "paused"}, nil
}
func (b *testBackend) Confirm(_ context.Context, id string, revision int64, action string, result []byte) (session.Session, error) {
	b.confirmID, b.confirmRevision, b.confirmAction = id, revision, action
	b.confirmResult = append([]byte(nil), result...)
	return session.Session{ID: id, Revision: revision + 1, Status: "paused"}, b.confirmErr
}
func (b *testBackend) Retry(_ context.Context, id string, revision int64, action string) (session.Session, error) {
	b.retryID, b.retryRevision, b.retryAction = id, revision, action
	return session.Session{ID: id, Revision: revision + 1, Status: "paused"}, b.retryErr
}
func (b *testBackend) Failure(_ context.Context, id string) (session.Failure, error) {
	b.failureID = id
	return b.failureResult, b.failureErr
}
func (b *testBackend) ReadEventBatch(context.Context, string, int64) (session.Session, []session.Event, int64, error) {
	b.readCalls++
	return b.readState, b.readEvents, b.readCursor, b.readErr
}
func (b *testBackend) Workflow(context.Context, string) (workflow.Definition, error) {
	return workflow.Definition{}, nil
}
func (b *testBackend) Subscribe(context.Context, string, int64) (<-chan StreamItem, func()) {
	return make(chan StreamItem), func() {}
}

type sessionListTestBackend struct {
	*testBackend
	sessions []session.SessionSummary
	pages    map[string]session.SessionPage
	cursors  []string
	listErr  error
}

type eventPageTestBackend struct {
	*testBackend
	pages   map[int64][]session.Event
	cursors []int64
}

func (b *eventPageTestBackend) ReadEventPage(_ context.Context, id string, after int64, _ int) (session.Session, []session.Event, int64, error) {
	b.cursors = append(b.cursors, after)
	events := b.pages[after]
	next := after
	if len(events) > 0 {
		next = events[len(events)-1].Seq
	}
	return session.Session{ID: id, Revision: 3, Status: "paused"}, events, next, nil
}

func (b *sessionListTestBackend) ListSessions(_ context.Context, _ int, cursor string) (session.SessionPage, error) {
	b.cursors = append(b.cursors, cursor)
	if b.listErr != nil {
		return session.SessionPage{}, b.listErr
	}
	if page, ok := b.pages[cursor]; ok {
		return page, nil
	}
	return session.SessionPage{Items: b.sessions}, nil
}

func TestTUIShowsLiveOutputAndCurrentStep(t *testing.T) {
	m := model{
		ctx:   context.Background(),
		state: session.Session{ID: "session-a", Revision: 3, Status: "ready"},
		definition: workflow.Definition{
			Steps: []string{"inspect", "verify"},
			Nodes: []workflow.Node{{ID: "agent", Kind: "agent"}, {ID: "finish", Kind: "finish"}},
			Edges: []workflow.Edge{{From: "agent", To: "finish", When: "next"}},
		},
		input:  textinputModelForTest(),
		events: []session.Event{{Seq: 1, Type: "split", Data: []byte(`{"steps":["inspect","verify"]}`)}},
		cursor: 1, width: 100, height: 30,
	}
	m.syncViewport()
	frame := core.OutputFrame{Kind: "output_delta", OperationID: "op-1", NodeID: "agent", Step: 1, Text: "live model text"}
	m.Update(streamMsg{sessionID: "session-a", item: StreamItem{Output: &frame}})
	view := m.View()
	if !strings.Contains(view, "live model text") || !strings.Contains(view, "当前步骤 1/2 · inspect") || !strings.Contains(view, "agent(agent)") {
		t.Fatalf("view did not show live text, current step, and graph: %s", view)
	}
	if m.cursor != 1 {
		t.Fatalf("transient output advanced persistent cursor to %d", m.cursor)
	}
}

func TestNextStreamReturnsItemsAndSignalsClosedSubscriptions(t *testing.T) {
	items := make(chan StreamItem, 1)
	items <- StreamItem{Ready: true}
	item, ok := nextStream(items, "session-stream", 9)().(streamMsg)
	if !ok || item.sessionID != "session-stream" || item.generation != 9 || !item.item.Ready {
		t.Fatalf("stream item message = %#v", item)
	}
	close(items)
	closed, ok := nextStream(items, "session-stream", 10)().(streamClosedMsg)
	if !ok || closed.sessionID != "session-stream" || closed.generation != 10 {
		t.Fatalf("closed stream message = %#v", closed)
	}
}

func TestSessionShowsBoundModelAndDirectory(t *testing.T) {
	m := model{state: session.Session{ID: "s", WorkDir: "/project"}, input: textinputModelForTest()}
	view := m.View()
	if !strings.Contains(view, "/project") || !strings.Contains(view, "离线演示（固定响应，非真实模型）") {
		t.Fatalf("missing offline status or directory: %s", view)
	}
	m.state.WorkDir = ""
	m.definition.Model = &workflow.ModelConfig{Model: "example"}
	view = m.View()
	if !strings.Contains(view, "未知（服务端未提供）") || !strings.Contains(view, "OpenAI 兼容模型 · example") || strings.Contains(view, "离线演示") {
		t.Fatalf("incorrect remote or model status: %s", view)
	}
}

func TestSessionModelInfoReportsSnapshotAndUnknownUsageHonestly(t *testing.T) {
	m := model{
		state: session.Session{ID: "s", Status: "paused", WorkflowVersion: "workflow-v1"},
		definition: workflow.Definition{Model: &workflow.ModelConfig{
			Model: "bound-model", BaseURL: "http://127.0.0.1:1234/v1", APIKeyEnv: "JIG_MODEL_KEY", TimeoutMS: 45000,
		}},
		events: []session.Event{{Type: "plan"}, {Type: "split"}, {Type: "phase"}, {Type: "phase"}},
		input:  textinputModelForTest(), width: 100, height: 30,
	}
	lines := strings.Join(m.sessionModelInfo(), "\n")
	for _, want := range []string{"bound-model", "JIG_MODEL_KEY", "plan 1 · split 1 · phase 2", "底层模型请求数/延迟：未单独采集", "token 输入/输出：未知"} {
		if !strings.Contains(lines, want) {
			t.Errorf("session model info missing %q: %s", want, lines)
		}
	}
	if strings.Contains(lines, "0 tokens") || strings.Contains(lines, "private-key") {
		t.Fatalf("session model info invented usage or exposed a credential: %s", lines)
	}
}

func TestSettingsPageSeparatesRemoteScopeAndKeepsSafeSources(t *testing.T) {
	local := model{
		page: pageSettings, width: 100, height: 30, settingsModel: settingsModel{runtimeSettingsLoaded: true,
			runtimeSettings: RuntimeSettings{Scope: "本地进程", Supported: true, Values: map[string]RuntimeValue{
				"db":               {Value: "/tmp/jig/state.db", Source: "default"},
				"model":            {Value: "local-model", Source: "JIG_MODEL"},
				"model-base-url":   {Value: "http://127.0.0.1:1234/v1", Source: "argument"},
				"model-timeout-ms": {Value: "30000", Source: "default"},
				"api-key-env":      {Value: "JIG_MODEL_KEY", Source: "JIG_API_KEY_ENV"},
			}}},
	}
	local.syncViewport()
	localView := strings.Join(append(local.settingsPageContent(), local.settingsLogLines()...), "\n")
	for _, want := range []string{"本地进程", "local-model", "来源：JIG_MODEL", "/tmp/jig/state.db", "JIG_MODEL_KEY", "/settings model JSON_OBJECT"} {
		if !strings.Contains(localView, want) {
			t.Errorf("local settings missing %q: %s", want, localView)
		}
	}
	if strings.Contains(localView, "private-key") {
		t.Fatal("local settings displayed a credential value")
	}

	remote := model{
		page: pageSettings, width: 100, height: 30, settingsModel: settingsModel{runtimeSettingsLoaded: true,
			runtimeSettings: RuntimeSettings{Scope: "服务端（只读）", Supported: true, ReadOnly: true,
				ClientValues: map[string]RuntimeValue{"server": {Value: "http://127.0.0.1:8080", Source: "argument"}, "workdir": {Value: "client/request", Source: "argument"}},
				Values:       map[string]RuntimeValue{"workdir": {Value: "/srv/work", Source: "JIG_WORKDIR"}, "model": {Value: "server-model", Source: "JIG_MODEL"}},
			}},
	}
	remote.syncViewport()
	remoteView := strings.Join(append(remote.settingsPageContent(), remote.settingsLogLines()...), "\n")
	for _, want := range []string{"客户端服务地址", "client/request", "/srv/work", "server-model", "只读", "服务端需通过自身 CLI"} {
		if !strings.Contains(remoteView, want) {
			t.Errorf("remote settings missing %q: %s", want, remoteView)
		}
	}
	if strings.Contains(remoteView, "/tmp/jig/state.db") || strings.Contains(remoteView, "JIG_MODEL_KEY") {
		t.Fatalf("remote settings mixed client DB or local credentials into the server scope: %s", remoteView)
	}

	oldServer := model{settingsModel: settingsModel{runtimeSettingsLoaded: true, runtimeSettings: RuntimeSettings{Scope: "服务端（只读）", ReadOnly: true, Supported: false}}}
	lines := strings.Join(oldServer.settingsLogLines(), "\n")
	if strings.Contains(lines, "模型：未配置") || !strings.Contains(lines, "不支持/未知") {
		t.Fatalf("old server config was treated as empty local config: %s", lines)
	}
}

func TestParseRuntimeModelUsesSafeCurrentReferencesAndRejectsUnknownFields(t *testing.T) {
	current := RuntimeSettings{Values: map[string]RuntimeValue{
		"api-key-env":      {Value: "JIG_EXISTING_KEY", Source: "JIG_API_KEY_ENV"},
		"model-timeout-ms": {Value: "45000", Source: "JIG_MODEL_TIMEOUT_MS"},
	}}
	modelConfig, err := parseRuntimeModel(`{"model":" next ","base_url":" http://127.0.0.1:1234/v1 "}`, current)
	if err != nil {
		t.Fatal(err)
	}
	if modelConfig.Model != "next" || modelConfig.BaseURL != "http://127.0.0.1:1234/v1" || modelConfig.APIKeyEnv != "JIG_EXISTING_KEY" || modelConfig.TimeoutMS != 45000 {
		t.Fatalf("model config=%+v", modelConfig)
	}
	if _, err := parseRuntimeModel(`{"model":"next","base_url":"http://127.0.0.1/v1","api_key":"secret"}`, current); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unknown credential field error=%v", err)
	}
}

func TestSettingsUpdateFailureKeepsCurrentValuesAndCanRefresh(t *testing.T) {
	ctx := context.Background()
	service, err := core.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	service.SetDefaultModel(&workflow.ModelConfig{Model: "old-model", BaseURL: "http://127.0.0.1:1234/v1", TimeoutMS: 30000})
	backend := NewLocalBackend(service, RuntimeSettings{Values: map[string]RuntimeValue{
		"model":            {Value: "old-model", Source: "JIG_MODEL"},
		"model-base-url":   {Value: "http://127.0.0.1:1234/v1", Source: "JIG_MODEL_BASE_URL"},
		"model-timeout-ms": {Value: "30000", Source: "default"},
	}}, validateTestRuntimeModel)
	m := model{
		ctx: ctx, backend: backend, page: pageSettings, settingsModel: settingsModel{runtimeSettingsLoaded: true,
			runtimeSettings: RuntimeSettings{Values: map[string]RuntimeValue{
				"model": {Value: "old-model", Source: "JIG_MODEL"},
			}}},
	}
	cmd := m.submit(`/settings model {"model":"bad-model","base_url":"file:///invalid"}`)
	if cmd == nil {
		t.Fatal("invalid model update returned no operation")
	}
	updated, _ := m.Update(cmd())
	m = *(updated.(*model))
	if m.runtimeSettings.Values["model"].Value != "old-model" || m.runtimeSettingsError == "" {
		t.Fatalf("failed settings update changed values or hid its error: %+v error=%q", m.runtimeSettings, m.runtimeSettingsError)
	}
	refresh := m.submit("/settings refresh")
	if refresh == nil {
		t.Fatal("settings refresh returned no operation")
	}
	refreshed, _ := m.Update(refresh())
	m = *(refreshed.(*model))
	if !m.runtimeSettingsLoaded || m.runtimeSettings.Values["model"].Value != "old-model" || m.runtimeSettingsError != "" {
		t.Fatalf("settings refresh did not restore the current view: %+v error=%q", m.runtimeSettings, m.runtimeSettingsError)
	}
}

func TestSettingsUpdateReadsCurrentValuesBeforeApplying(t *testing.T) {
	ctx := context.Background()
	service, err := core.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	service.SetDefaultModel(&workflow.ModelConfig{
		Model: "old-model", BaseURL: "http://127.0.0.1:1234/v1", APIKeyEnv: "JIG_EXISTING_KEY", TimeoutMS: 45000,
	})
	backend := NewLocalBackend(service, RuntimeSettings{Values: map[string]RuntimeValue{
		"model":            {Value: "old-model", Source: "JIG_MODEL"},
		"model-base-url":   {Value: "http://127.0.0.1:1234/v1", Source: "JIG_MODEL_BASE_URL"},
		"api-key-env":      {Value: "JIG_EXISTING_KEY", Source: "JIG_API_KEY_ENV"},
		"model-timeout-ms": {Value: "45000", Source: "JIG_MODEL_TIMEOUT_MS"},
	}}, validateTestRuntimeModel)
	m := model{ctx: ctx, backend: backend, page: pageSettings}
	cmd := m.submit(`/settings model {"model":"next-model","base_url":"http://127.0.0.1:1234/v1"}`)
	if cmd == nil || !m.runtimeSettingsLoading || m.runtimeSettingsLoaded || m.runtimeModelPendingInput == "" {
		t.Fatalf("model update did not read current settings first: cmd=%v state=%+v", cmd != nil, m)
	}
	refreshed, update := m.Update(cmd())
	m = *(refreshed.(*model))
	if update == nil || !m.runtimeSettingsLoaded || m.runtimeModelPendingInput != "" {
		t.Fatalf("current settings were not loaded before update: update=%v state=%+v", update != nil, m)
	}
	finished, _ := m.Update(update())
	m = *(finished.(*model))
	settings, err := backend.RuntimeSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if settings.Values["model"].Value != "next-model" || settings.Values["api-key-env"].Value != "JIG_EXISTING_KEY" || settings.Values["model-timeout-ms"].Value != "45000" {
		t.Fatalf("model update did not preserve optional current values: %+v", settings.Values)
	}
}

func TestSettingsUpdateReadFailureDoesNotApplyAndCanRecover(t *testing.T) {
	ctx := context.Background()
	service, err := core.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	service.SetDefaultModel(&workflow.ModelConfig{Model: "old-model", BaseURL: "http://127.0.0.1:1234/v1", TimeoutMS: 30000})
	local := NewLocalBackend(service, RuntimeSettings{Values: map[string]RuntimeValue{
		"model":            {Value: "old-model", Source: "JIG_MODEL"},
		"model-base-url":   {Value: "http://127.0.0.1:1234/v1", Source: "JIG_MODEL_BASE_URL"},
		"model-timeout-ms": {Value: "30000", Source: "default"},
	}}, validateTestRuntimeModel)
	backend := &failingRuntimeSettingsBackend{LocalBackend: local, failNextRead: true}
	m := model{ctx: ctx, backend: backend, page: pageSettings}
	cmd := m.submit(`/settings model {"model":"next-model","base_url":"http://127.0.0.1:1234/v1"}`)
	if cmd == nil {
		t.Fatal("settings update did not request current values")
	}
	failed, _ := m.Update(cmd())
	m = *(failed.(*model))
	current, err := local.RuntimeSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if current.Values["model"].Value != "old-model" || m.runtimeModelPendingInput != "" || !strings.Contains(m.status, "未修改") {
		t.Fatalf("read failure changed settings or left an unhandled update: model=%q pending=%q status=%q", current.Values["model"].Value, m.runtimeModelPendingInput, m.status)
	}
	refresh := m.submit("/settings refresh")
	if refresh == nil {
		t.Fatal("refresh after read failure returned no command")
	}
	refreshed, _ := m.Update(refresh())
	m = *(refreshed.(*model))
	if !m.runtimeSettingsLoaded || m.runtimeSettingsError != "" {
		t.Fatalf("settings read did not recover: loaded=%t err=%q", m.runtimeSettingsLoaded, m.runtimeSettingsError)
	}
}

func TestViewKeepsSessionHeaderVisibleWithLargeGraph(t *testing.T) {
	nodes := []workflow.Node{
		{ID: "plan", Kind: "plan"}, {ID: "split", Kind: "split"},
		{ID: "agent", Kind: "agent"}, {ID: "step_end", Kind: "step_end"},
		{ID: "finish", Kind: "finish"},
	}
	edges := []workflow.Edge{
		{From: "plan", To: "split", When: "next"},
		{From: "split", To: "agent", When: "next"},
		{From: "agent", To: "step_end", When: "next"},
		{From: "step_end", To: "agent", When: "more_steps"},
		{From: "step_end", To: "finish", When: "done"},
	}
	m := model{
		state:      session.Session{ID: "session-a", Revision: 2, Status: "paused"},
		definition: workflow.Definition{Nodes: nodes, Edges: edges},
		events:     []session.Event{{Type: "split", Data: []byte(`{"plan":[{"id":"inspect","title":"Inspect input"},{"id":"verify","title":"Verify output"}]}`)}},
		input:      textinputModelForTest(), width: 140, height: 40,
		status: "推进完成：paused（revision 2）",
	}
	m.syncViewport()
	m.partial.WriteString("transient output chunk")
	view := m.View()
	if !strings.Contains(view, "会话 session-a") || !strings.Contains(view, "paused") || !strings.Contains(view, "revision 2") {
		t.Fatalf("session status header was not rendered: %s", view)
	}
	if rows := strings.Count(view, "\n") + 1; rows > m.height {
		t.Fatalf("view uses %d rows in a %d-row terminal", rows, m.height)
	}
}

func TestSmallTerminalTruncatesLargeGraphAndKeepsInput(t *testing.T) {
	nodes := make([]workflow.Node, 26)
	edges := make([]workflow.Edge, 25)
	for i := range nodes {
		nodes[i] = workflow.Node{ID: fmt.Sprintf("node-%02d", i), Kind: "agent"}
		if i > 0 {
			edges[i-1] = workflow.Edge{From: nodes[i-1].ID, To: nodes[i].ID}
		}
	}
	m := model{
		state:      session.Session{ID: "tiny-term", Revision: 4, Status: "paused"},
		definition: workflow.Definition{Nodes: nodes, Edges: edges},
		input:      textinputModelForTest(), width: 80, height: 12,
		status: "推进已暂停",
	}
	m.syncViewport()
	view := m.View()
	if rows := strings.Count(view, "\n") + 1; rows > m.height {
		t.Fatalf("view uses %d rows in a %d-row terminal: %s", rows, m.height, view)
	}
	for _, want := range []string{"Jig · 交互 TUI", "会话 tiny-term", "paused", "已截断，隐藏", "> "} {
		if !strings.Contains(view, want) {
			t.Errorf("small-terminal view missing %q: %s", want, view)
		}
	}
}

func TestKeyboardNavigationHelpAndBackPreserveInput(t *testing.T) {
	input := textinput.New()
	input.SetValue("draft task")
	m := model{
		input:  input,
		state:  session.Session{ID: "session-a", Status: "ready"},
		status: "会话已打开",
		width:  80,
		height: 24,
	}
	m.syncViewport()

	for _, key := range []tea.KeyType{tea.KeyTab, tea.KeyDown, tea.KeyEnter} {
		updated, _ := m.Update(tea.KeyMsg{Type: key})
		m = *updated.(*model)
	}
	if m.page != pageWorkflow || m.navFocused {
		t.Fatalf("keyboard selection opened page=%v navFocused=%t", m.page, m.navFocused)
	}
	if !m.input.Focused() {
		t.Fatal("opening the workflow page did not return keyboard focus to the command input")
	}

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyF1})
	m = *updated.(*model)
	if m.page != pageHelp || m.previousPage != pageWorkflow {
		t.Fatalf("help page=%v previous=%v", m.page, m.previousPage)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = *updated.(*model)
	if m.page != pageWorkflow {
		t.Fatalf("Escape from help returned to page %v", m.page)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = *updated.(*model)
	if m.page != pageHome || m.input.Value() != "draft task" {
		t.Fatalf("Escape returned to page=%v with input=%q", m.page, m.input.Value())
	}
}

func TestTextHelpCommandAndSessionShortcutsRemainAvailable(t *testing.T) {
	input := textinput.New()
	m := model{input: input, state: session.Session{ID: "session-a", Status: "ready"}}
	m.setPage(pageSettings)
	m.submit("/help")
	if m.page != pageHelp {
		t.Fatalf("/help opened page %v", m.page)
	}
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = *updated.(*model)
	if m.page != pageSettings {
		t.Fatalf("Escape returned to page %v", m.page)
	}
	cmd := m.submit("/new")
	if m.page != pageSessions || cmd == nil || !m.loading {
		t.Fatalf("/new page=%v command=%t loading=%t", m.page, cmd != nil, m.loading)
	}
}

func TestLeftArrowStillMovesTheTextInputCursor(t *testing.T) {
	input := textinput.New()
	input.SetValue("ab")
	input.Focus()
	m := model{input: input}
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m = *updated.(*model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	m = *updated.(*model)
	if got := m.input.Value(); got != "axb" {
		t.Fatalf("left arrow did not move the input cursor: %q", got)
	}
}

func TestSessionsAndSwitchCommandsKeepTheirBackendBehavior(t *testing.T) {
	backend := &sessionListTestBackend{
		testBackend: &testBackend{},
		sessions:    []session.SessionSummary{{ID: "recent1", Status: "paused", WorkDir: "/project", WorkflowVersion: "workflow-v1"}},
	}
	m := model{ctx: context.Background(), backend: backend, state: session.Session{ID: "current", Status: "ready"}, input: textinputModelForTest(), width: 100, height: 30}
	listCmd := m.submit("/sessions")
	if listCmd == nil || m.page != pageSessions {
		t.Fatalf("/sessions page=%v command=%t", m.page, listCmd != nil)
	}
	listMsg := listCmd().(sessionsMsg)
	m.Update(listMsg)
	if view := m.View(); !strings.Contains(view, "recent1") || !strings.Contains(view, "本地路径: /project") {
		t.Fatalf("/sessions did not show a selectable local summary: %s", view)
	}

	switchCmd := m.submit("/switch target-session")
	if switchCmd == nil || m.page != pageSessions || !m.loading {
		t.Fatalf("/switch page=%v command=%t loading=%t", m.page, switchCmd != nil, m.loading)
	}
	if !m.input.Focused() {
		t.Fatal("switching sessions did not restore input focus")
	}
	loaded := sessionLoadMessage(switchCmd)
	if backend.statusID != "target-session" || loaded.state.ID != "target-session" {
		t.Fatalf("/switch requested %q and loaded %+v", backend.statusID, loaded.state)
	}
}

func TestFailureQueryAndRecoveryCommandsUseDurableRevision(t *testing.T) {
	backend := &testBackend{failureResult: session.Failure{
		Session:  session.Session{ID: "session-recovery", Status: "pending_confirmation"},
		Revision: 7,
		Status:   "pending_confirmation",
		Events:   []session.Event{{Seq: 13, Type: "action_pending_confirmation", NodeID: "build"}},
		Actions:  []session.Action{{Key: "command:build", HasResult: false}},
		Recovery: []string{"confirm", "retry"},
	}}
	m := model{
		width: 120, height: 36, ctx: context.Background(), backend: backend, input: textinputModelForTest(),
		state:      session.Session{ID: "session-recovery", Revision: 7, Status: "pending_confirmation"},
		generation: 3,
	}
	query := m.submit("/failure")
	if query == nil {
		t.Fatal("failure query returned no operation")
	}
	updated, _ := m.Update(query())
	m = *updated.(*model)
	if backend.failureID != "session-recovery" || !hasRecovery(m.diagnosis.Recovery, "confirm") || !hasRecovery(m.diagnosis.Recovery, "retry") || !strings.Contains(m.status, "revision 7") || !strings.Contains(m.View(), "action_pending_confirmation") {
		t.Fatalf("failure details were not reflected: status=%q recovery=%v log=%v", m.status, m.diagnosis.Recovery, m.log)
	}
	if hasRecovery(m.diagnosis.Recovery, "unknown") {
		t.Fatal("unknown recovery action was reported as available")
	}

	if cmd := m.submit(`/confirm command:build {broken}`); cmd != nil || !strings.Contains(m.status, "必须是合法 JSON") {
		t.Fatalf("malformed confirmation status=%q command=%t", m.status, cmd != nil)
	}
	confirmed := m.submit(`/confirm command:build {"exit_code":0,"stdout":"ok"}`)
	if confirmed == nil {
		t.Fatal("valid confirmation returned no operation")
	}
	confirmation := confirmed().(actionMsg)
	if backend.confirmID != "session-recovery" || backend.confirmRevision != 7 || backend.confirmAction != "command:build" || string(backend.confirmResult) != `{"exit_code":0,"stdout":"ok"}` || confirmation.state.Revision != 8 {
		t.Fatalf("confirmation request=%+v result=%s msg=%+v", backend, backend.confirmResult, confirmation)
	}
	updated, refresh := m.Update(confirmation)
	m = *updated.(*model)
	if m.inFlight || m.state.Revision != 8 {
		t.Fatalf("confirmation completion state=%+v", m.state)
	}

	if len(m.diagnosis.Recovery) != 0 || m.submit("/retry") != nil {
		t.Fatal("confirmation left obsolete recovery options available")
	}
	backend.readState = session.Session{ID: "session-recovery", Revision: 9, Status: "failed"}
	backend.failureResult = session.Failure{Session: backend.readState, Revision: 9, Status: "failed", Recovery: []string{"retry"}}
	_, diagnose := m.Update(refresh())
	m.Update(diagnose())
	retry := m.submit("/retry")
	if retry == nil {
		t.Fatal("retry authorization returned no operation")
	}
	retried := retry().(actionMsg)
	if backend.retryID != "session-recovery" || backend.retryRevision != 9 || backend.retryAction != "" || retried.state.Revision != 10 {
		t.Fatalf("retry request=%+v msg=%+v", backend, retried)
	}
}

func TestSubmitGuardsLoadingModelSelectionAndRuntimeSettings(t *testing.T) {
	m := model{input: textinputModelForTest(), state: session.Session{ID: "session-a"}, loading: true}
	if cmd := m.submit("task"); cmd != nil || !strings.Contains(m.status, "正在读取") {
		t.Fatalf("loading guard status=%q command=%t", m.status, cmd != nil)
	}
	if cmd := m.submit("/help"); cmd != nil || m.page != pageHelp {
		t.Fatalf("help was unavailable during load: page=%v command=%t", m.page, cmd != nil)
	}

	m = model{
		input: textinputModelForTest(), newSession: true, demoAllowed: true,
		definition: workflow.Definition{Model: &workflow.ModelConfig{Model: "bound-model"}},
	}
	if cmd := m.submit("blocked task"); cmd != nil || !strings.Contains(m.status, "/model 确认") {
		t.Fatalf("model selection gate status=%q command=%t", m.status, cmd != nil)
	}
	m.submit("/model")
	if !m.modelAllowed || !strings.Contains(m.status, "已确认") {
		t.Fatalf("model confirmation state allowed=%t status=%q", m.modelAllowed, m.status)
	}

	m = model{input: textinputModelForTest(), newSession: true}
	if cmd := m.submit("offline task"); cmd != nil || !strings.Contains(m.status, "/demo") {
		t.Fatalf("offline selection gate status=%q command=%t", m.status, cmd != nil)
	}
	m.submit("/demo")
	if !m.demoAllowed || !strings.Contains(m.status, "离线演示") {
		t.Fatalf("offline demo choice allowed=%t status=%q", m.demoAllowed, m.status)
	}

	m = model{input: textinputModelForTest(), state: session.Session{ID: "s"}, settingsModel: settingsModel{runtimeSettingsBusy: true}}
	if cmd := m.submit("/new"); cmd != nil || !strings.Contains(m.status, "模型设置正在应用") {
		t.Fatalf("new session during settings update status=%q command=%t", m.status, cmd != nil)
	}
}

func TestSessionShortIDAmbiguityIsReportedBeforeOpening(t *testing.T) {
	backend := &sessionListTestBackend{testBackend: &testBackend{}}
	m := model{
		ctx: context.Background(), backend: backend, input: textinputModelForTest(), sessionListModel: sessionListModel{sessions: []session.SessionSummary{{ID: "abcdef0011111111"}, {ID: "abcdef0022222222"}}},
	}
	if cmd := m.submit("/switch ABCDEF00"); cmd != nil || !strings.Contains(m.status, "匹配多个") {
		t.Fatalf("ambiguous short ID status=%q command=%t", m.status, cmd != nil)
	}
	cmd := m.submit("/switch abcdef001")
	if cmd == nil {
		t.Fatal("unique short ID did not open a session")
	}
	_ = sessionLoadMessage(cmd)
	if backend.statusID != "abcdef0011111111" {
		t.Fatalf("short ID resolved to %q", backend.statusID)
	}
}

func TestSessionListSearchPaginationAndKeyboardSelectionUseStableIDs(t *testing.T) {
	firstID := strings.Repeat("1", 32)
	secondID := strings.Repeat("2", 32)
	thirdID := strings.Repeat("3", 32)
	backend := &sessionListTestBackend{
		testBackend: &testBackend{},
		pages: map[string]session.SessionPage{
			"": {Items: []session.SessionSummary{
				{ID: firstID, Status: "ready", WorkDir: "/work/one", WorkflowVersion: "v1"},
				{ID: secondID, Status: "paused", WorkDir: "/work/two", WorkflowVersion: "v1"},
			}, NextCursor: "opaque-page-2"},
			"opaque-page-2": {Items: []session.SessionSummary{{ID: thirdID, Status: "failed", WorkDir: "/remote/terminal", WorkflowVersion: "v2"}}},
		},
	}
	m := model{ctx: context.Background(), backend: backend, input: textinputModelForTest(), state: session.Session{ID: "old", Status: "ready"}}
	list := m.submit("/sessions")
	m.Update(list().(tea.Msg))
	if len(m.sessions) != 2 || m.sessionNext != "opaque-page-2" {
		t.Fatalf("first session page = %+v next=%q", m.sessions, m.sessionNext)
	}
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = *updated.(*model)
	if m.sessionIndex != 1 {
		t.Fatalf("selected index=%d, want second row", m.sessionIndex)
	}
	updated, open := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = *updated.(*model)
	if open == nil {
		t.Fatal("Enter did not open the selected session")
	}
	loaded := sessionLoadMessage(open)
	if backend.statusID != secondID || loaded.state.ID != secondID {
		t.Fatalf("selected short ID did not resolve to stable ID: status=%q loaded=%+v", backend.statusID, loaded.state)
	}

	m = model{ctx: context.Background(), backend: backend, input: textinputModelForTest()}
	list = m.submit("/sessions")
	m.Update(list().(tea.Msg))
	next := m.submit("/sessions next")
	m.Update(next().(tea.Msg))
	if len(m.sessions) != 1 || m.sessions[0].ID != thirdID || len(m.sessionPages) != 2 || backend.cursors[len(backend.cursors)-1] != "opaque-page-2" {
		t.Fatalf("next page = %+v pages=%v cursors=%v", m.sessions, m.sessionPages, backend.cursors)
	}
	prev := m.submit("/sessions prev")
	m.Update(prev().(tea.Msg))
	if len(m.sessions) != 2 || m.sessions[0].ID != firstID || len(m.sessionPages) != 1 {
		t.Fatalf("previous page = %+v pages=%v", m.sessions, m.sessionPages)
	}
	find := m.submit("/find terminal")
	m.Update(find().(tea.Msg))
	if len(m.sessions) != 1 || m.sessions[0].ID != thirdID || m.sessionIndex != 0 {
		t.Fatalf("find did not locate summary across pages: %+v index=%d", m.sessions, m.sessionIndex)
	}
}

func TestRemoteSessionSummaryLabelsServerPathAndUnknownTime(t *testing.T) {
	m := model{
		backend: &HTTPBackend{},
		page:    pageSessions,
		width:   100,
		height:  30,

		input: textinputModelForTest(), sessionListModel: sessionListModel{sessions: []session.SessionSummary{{
			ID: strings.Repeat("a", 32), Status: "paused", WorkDir: "/server/work", WorkflowVersion: "v1",
		}}},
	}
	m.syncViewport()
	view := m.View()
	if !strings.Contains(view, "服务端路径: /server/work") || !strings.Contains(view, "更新 未知") || !strings.Contains(view, "aaaaaaaa") {
		t.Fatalf("remote session summary mislabeled path or time: %s", view)
	}
}

func TestSessionDetailsExposeAvailableRecoveryAndDurableEventSequence(t *testing.T) {
	m := model{page: pageSessions, state: session.Session{ID: "s", Status: "pending_confirmation"}, diagnosis: session.Failure{Recovery: []string{"confirm", "retry"}}, input: textinputModelForTest()}
	if !strings.Contains(strings.Join(m.pageContent(), "\n"), "/confirm") || !strings.Contains(strings.Join(m.pageContent(), "\n"), "/retry") {
		t.Fatalf("pending confirmation page lacks recovery options: %v", m.pageContent())
	}
	event := session.Event{Seq: 17, Type: "message", Data: []byte(`{"text":"persisted"}`)}
	if got := renderEvent(event); !strings.Contains(got, "[17]") || !strings.Contains(got, "persisted") {
		t.Fatalf("durable event history lacks sequence or message: %q", got)
	}
}

func TestTUILoadsDurableHistoryThroughEventPagesBeforeSubscribing(t *testing.T) {
	firstPage := make([]session.Event, 100)
	for index := range firstPage {
		firstPage[index] = session.Event{Seq: int64(index + 1), Type: "step_completed"}
	}
	backend := &eventPageTestBackend{
		testBackend: &testBackend{},
		pages: map[int64][]session.Event{
			0:   firstPage,
			100: {{Seq: 101, Type: "message"}, {Seq: 102, Type: "paused"}},
			102: {},
		},
	}
	m := model{ctx: context.Background(), backend: backend}
	loaded := m.loadSession("session-history", false)().(loadedMsg)
	if loaded.err != nil || loaded.state.ID != "session-history" || loaded.cursor != 102 || len(loaded.events) != 102 {
		t.Fatalf("paged history load = %+v", loaded)
	}
	if len(backend.cursors) != 2 || backend.cursors[0] != 0 || backend.cursors[1] != 100 {
		t.Fatalf("event page cursors = %v", backend.cursors)
	}
}

func TestSessionListAndHistoryQueriesCanBeRetriedAfterErrors(t *testing.T) {
	backend := &sessionListTestBackend{
		testBackend: &testBackend{},
		sessions:    []session.SessionSummary{{ID: "recent1", Status: "ready"}},
		listErr:     fmt.Errorf("temporary connection failure"),
	}
	m := model{ctx: context.Background(), backend: backend, input: textinputModelForTest(), width: 80, height: 24}
	list := m.submit("/sessions")
	updated, _ := m.Update(list().(tea.Msg))
	m = *updated.(*model)
	if !strings.Contains(m.status, "temporary connection failure") || len(m.sessions) != 0 {
		t.Fatalf("list query error was hidden or treated as an empty result: status=%q sessions=%+v", m.status, m.sessions)
	}
	backend.listErr = nil
	list = m.submit("/sessions")
	updated, _ = m.Update(list().(tea.Msg))
	m = *updated.(*model)
	if len(m.sessions) != 1 || m.sessions[0].ID != "recent1" {
		t.Fatalf("session list retry failed: %+v", m.sessions)
	}

	backend.testBackend.readErr = fmt.Errorf("event query failed")
	m.state = session.Session{ID: "session-history", Status: "paused"}
	m.newSession = false
	history := m.submit("/history")
	loaded := sessionLoadMessage(history)
	updated, _ = m.Update(loaded)
	m = *updated.(*model)
	if !strings.Contains(m.status, "event query failed") {
		t.Fatalf("history query error was hidden: %q", m.status)
	}
	backend.testBackend.readErr = nil
	history = m.submit("/history")
	loaded = sessionLoadMessage(history)
	if loaded.err != nil || loaded.state.ID != "session-history" {
		t.Fatalf("history retry = %+v", loaded)
	}
}

func TestNarrowTerminalKeepsNavigationAndInputWithinBounds(t *testing.T) {
	input := textinput.New()
	input.SetValue("中文任务 draft")
	m := model{
		state:      session.Session{ID: "a-session-with-a-long-identifier", Revision: 4, Status: "paused", WorkflowVersion: "a-very-long-workflow-version"},
		definition: workflow.Definition{Nodes: []workflow.Node{{ID: "very-long-agent-node-name", Kind: "agent"}}, Edges: []workflow.Edge{{From: "very-long-agent-node-name", To: "very-long-agent-node-name"}}},
		input:      input,
		width:      48,
		height:     12,
		status:     "这是一个很长的状态诊断，窄终端上应截断但仍保留主要状态和输入提示。",
		log:        []string{"已提交的会话消息"},
	}
	m.input.Width = m.width - 4
	m.syncViewport()

	view := m.View()
	if rows := strings.Count(view, "\n") + 1; rows > m.height {
		t.Fatalf("narrow view uses %d rows in a %d-row terminal: %s", rows, m.height, view)
	}
	for i, line := range strings.Split(view, "\n") {
		if columns := lipgloss.Width(line); columns > m.width {
			t.Errorf("line %d uses %d columns in a %d-column terminal: %q", i+1, columns, m.width, line)
		}
	}
	for _, want := range []string{"Jig · 交互 TUI", "会话 a-session", "paused", "已提交的会话消息", "Tab导航", "> "} {
		if !strings.Contains(view, want) {
			t.Errorf("narrow view missing %q: %s", want, view)
		}
	}
}

func TestHelpPageFitsShortTerminalHeights(t *testing.T) {
	for height := 12; height <= 18; height++ {
		m := model{
			state:  session.Session{ID: "session-a", Revision: 2, Status: "ready"},
			input:  textinputModelForTest(),
			page:   pageHelp,
			width:  48,
			height: height,
			status: "会话已打开",
		}
		m.syncViewport()
		view := m.View()
		if rows := strings.Count(view, "\n") + 1; rows > height {
			t.Errorf("help view uses %d rows in a %d-row terminal: %s", rows, height, view)
		}
	}
}

func TestSubmitAppendsUserMessageAtCurrentRevision(t *testing.T) {
	backend := &testBackend{}
	m := model{ctx: context.Background(), backend: backend, state: session.Session{ID: "session-a", Revision: 7, Status: "ready"}}
	cmd := m.submit("please inspect the project")
	if cmd == nil {
		t.Fatal("submit returned no command")
	}
	msg := cmd().(actionMsg)
	updated, _ := m.Update(msg)
	if updated == nil {
		t.Fatal("unexpected model update")
	}
	if backend.appendedID != "session-a" || backend.appendedRevision != 7 || backend.appendedText != "please inspect the project" {
		t.Fatalf("Append got id=%q revision=%d text=%q", backend.appendedID, backend.appendedRevision, backend.appendedText)
	}
}

func TestAdvanceCapturesSessionAndRevisionBeforeAsyncExecution(t *testing.T) {
	backend := &testBackend{}
	m := model{ctx: context.Background(), backend: backend, state: session.Session{ID: "session-a", Revision: 9, Status: "ready"}}
	cmd := m.submit("/run")
	m.state = session.Session{ID: "session-b", Revision: 40, Status: "ready"}
	msg := cmd().(actionMsg)
	if backend.advancedID != "session-a" || backend.advancedRevision != 9 {
		t.Fatalf("Advance got id=%q revision=%d", backend.advancedID, backend.advancedRevision)
	}
	if msg.sessionID != "session-a" || msg.state.ID != "session-a" {
		t.Fatalf("action result = %+v", msg)
	}
}

func TestOldStreamMessageCannotContaminateSwitchedSession(t *testing.T) {
	m := model{state: session.Session{ID: "new-session"}, generation: 4}
	frame := core.OutputFrame{Kind: "output_delta", OperationID: "op-1", NodeID: "agent", Step: 1, Text: "live model text"}
	_, cmd := m.Update(streamMsg{
		generation: 3,
		sessionID:  "old-session",
		item:       StreamItem{Output: &frame},
	})
	if cmd != nil || m.partial.Len() != 0 || m.activeNode != "" {
		t.Fatal("stale stream message changed the active session")
	}
}

func TestOldRefreshCannotOverwriteSwitchedSession(t *testing.T) {
	m := model{state: session.Session{ID: "new-session", Revision: 3}, generation: 4}
	_, cmd := m.Update(refreshMsg{sessionID: "old-session", generation: 3, state: session.Session{ID: "old-session", Revision: 99}})
	if cmd != nil || m.state.ID != "new-session" || m.state.Revision != 3 {
		t.Fatalf("stale refresh changed active session: %+v", m.state)
	}
}

func TestOlderRefreshSnapshotCannotOverwriteNewerEventCursor(t *testing.T) {
	backend := &testBackend{readState: session.Session{ID: "session-a", Revision: 2, Status: "paused"}, readCursor: 7}
	m := model{
		ctx: context.Background(), backend: backend,
		state:  session.Session{ID: "session-a", Revision: 2, Status: "paused"},
		cursor: 7, generation: 2,
	}
	_, cmd := m.Update(refreshMsg{
		sessionID: "session-a", generation: 2, cursor: 1,
		state: session.Session{ID: "session-a", Revision: 1, Status: "ready"},
	})
	if cmd == nil || m.state.Revision != 2 || m.state.Status != "paused" || m.cursor != 7 {
		t.Fatalf("older snapshot overwrote committed state: state=%+v cursor=%d", m.state, m.cursor)
	}
	if backend.readCalls != 0 {
		t.Fatalf("fresh read ran before its command was executed: %d", backend.readCalls)
	}
	newer := cmd().(refreshMsg)
	m.Update(newer)
	if backend.readCalls != 1 || m.state.Revision != 2 || m.state.Status != "paused" {
		t.Fatalf("latest-cursor refresh was not applied: calls=%d state=%+v", backend.readCalls, m.state)
	}
}

func TestSSETransientFramesDoNotAdvanceDurableCursor(t *testing.T) {
	b := &HTTPBackend{}
	out := make(chan StreamItem, 4)
	input := "event: transient\ndata: {\"kind\":\"output_delta\",\"operation_id\":\"op-1\",\"node_id\":\"agent\",\"step\":2,\"text\":\"chunk\"}\n\n" +
		"id: 8\nevent: paused\ndata: {\"seq\":8,\"type\":\"paused\",\"session_id\":\"s\"}\n\n"
	cursor := b.readSSE(context.Background(), strings.NewReader(input), 5, out)
	if cursor != 8 {
		t.Fatalf("cursor = %d, want 8", cursor)
	}
	transient, durable := <-out, <-out
	if transient.Output == nil || transient.Output.Text != "chunk" || transient.Event != nil {
		t.Fatalf("transient frame = %+v", transient)
	}
	if durable.Event == nil || durable.Event.Seq != 8 || durable.Output != nil {
		t.Fatalf("durable frame = %+v", durable)
	}
}

func textinputModelForTest() textinput.Model { return textinput.New() }

func sessionLoadMessage(command tea.Cmd) loadedMsg {
	message := command()
	if loaded, ok := message.(loadedMsg); ok {
		return loaded
	}
	if batch, ok := message.(tea.BatchMsg); ok {
		for _, item := range batch {
			if item == nil {
				continue
			}
			if loaded, ok := item().(loadedMsg); ok {
				return loaded
			}
		}
	}
	return loadedMsg{err: fmt.Errorf("session load command returned %T", message)}
}

var _ tea.Model = (*model)(nil)

func TestTaskStartsOnlyAfterAppendSucceeds(t *testing.T) {
	for _, fail := range []bool{false, true} {
		b := &testBackend{}
		if fail {
			b.appendErr = fmt.Errorf("connection lost")
		}
		m := model{ctx: context.Background(), backend: b, state: session.Session{ID: "s", Revision: 2, Status: "ready"}, demoAllowed: true}
		cmd := m.submit("inspect")
		_, next := m.Update(cmd())
		if fail {
			if b.advancedID != "" {
				t.Fatal("advanced after uncertain append")
			}
			continue
		}
		if next == nil {
			t.Fatal("missing advance")
		}
		msg := next().(actionMsg)
		if b.advancedID != "s" || b.advancedRevision != 3 || msg.err != nil {
			t.Fatalf("advance: %+v", b)
		}
	}
}

func TestPausedEmptyEnterContinues(t *testing.T) {
	b := &testBackend{}
	m := model{ctx: context.Background(), backend: b, state: session.Session{ID: "s", Revision: 4, Status: "paused"}, input: textinputModelForTest(), demoAllowed: true}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("missing continue")
	}
	cmd()
	if b.advancedID != "s" || b.advancedRevision != 4 {
		t.Fatalf("advance: %+v", b)
	}
}

func TestFailureRefreshShowsDiagnosisAndRecovery(t *testing.T) {
	b := &testBackend{}
	m := model{width: 120, height: 36, ctx: context.Background(), backend: b, state: session.Session{ID: "s", Status: "failed"}, input: textinputModelForTest()}
	_, cmd := m.Update(refreshMsg{sessionID: "s", state: m.state})
	if cmd == nil {
		t.Fatal("missing failure query")
	}
	b.failureResult = session.Failure{Session: m.state, Status: "failed", Recovery: []string{"retry"}, Events: []session.Event{{Type: "failure_diagnostic", Data: []byte(`{"code":"model_timeout"}`)}}}
	m.Update(cmd())
	if !strings.Contains(m.status, "retry") || !strings.Contains(m.View(), "model_timeout") || !strings.Contains(m.View(), "/retry") {
		t.Fatalf("status=%s log=%v", m.status, m.log)
	}
}
