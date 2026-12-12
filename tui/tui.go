package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"jig/session"
	"jig/workflow"
)

var _ tea.Model = (*model)(nil)

type model struct {
	ctx                       context.Context
	backend                   Backend
	editorOptions             RunOptions
	workDir                   string
	initialID                 string
	state                     session.Session
	definition                workflow.Definition
	activeWorkflow            workflow.Definition
	activeWorkflowLoaded      bool
	activeWorkflowLoading     bool
	activeWorkflowRequest     uint64
	activeWorkflowError       string
	workflowDraft             []byte
	workflowDraftSource       string
	workflowDraftVersion      string
	workflowValidatedVersion  string
	workflowDiagnostic        string
	workflowBusy              bool
	workflowDraftDirty        bool
	workflowEditorStarting    bool
	workflowEditor            *EditorHandle
	workflowEditorReturned    bool
	workflowEditorConfirmURL  bool
	workflowRemoteEditorOpen  bool
	exitPending               bool
	events                    []session.Event
	cursor                    int64
	input                     textinput.Model
	commandHint               commandHint
	viewport                  viewport.Model
	width                     int
	height                    int
	log                       []string
	partial                   strings.Builder
	partialOp                 string
	retiredOp                 string
	partialBase               *int64
	streamLost                bool
	activeNode                string
	activeStep                int
	loading                   bool
	inFlight                  bool
	pendingWrites             map[string]uint64
	writeRequest              uint64
	writeEpoch                uint64
	requireRefresh            bool
	loadingSession            string
	writeFinishedDuringLoad   bool
	diagnosisRequest          uint64
	status                    string
	cancelWatch               func()
	refreshState              refreshState
	stream                    <-chan StreamItem
	generation                uint64
	newSession                bool
	demoAllowed               bool
	modelAllowed              bool
	preferOfflineDemo         bool
	requireModelChoice        bool
	page                      page
	previousPage              page
	modalBasePage             page
	modalBaseNavFocused       bool
	modalInput                textinput.Model
	modalScroll               int
	modalScrollFocused        bool
	navFocused                bool
	navSelection              int
	sessions                  []session.SessionSummary
	sessionNext               string
	sessionPages              []string
	sessionIndex              int
	sessionBusy               bool
	diagnosis                 session.Failure
	runtimeSettings           RuntimeSettings
	runtimeSettingsLoaded     bool
	runtimeSettingsLoading    bool
	runtimeSettingsBusy       bool
	runtimeSettingsError      string
	runtimeSettingsGeneration uint64
	runtimeModelPendingInput  string
	runtimeModelSetup         *setupModel
}

// Run opens or creates a session and runs the interactive interface.
func Run(ctx context.Context, backend Backend, workDir, sessionID string) error {
	return RunWithOptions(ctx, backend, workDir, sessionID, RunOptions{})
}

// RunWithOptions opens or creates a session and runs the interface with optional
// browser editor integration.
func RunWithOptions(ctx context.Context, backend Backend, workDir, sessionID string, options RunOptions) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	input := textinput.New()
	input.Placeholder = "输入问题或任务 · /task 明确提交任务"
	input.Prompt = "> "
	input.CharLimit = 12000
	input.Focus()
	m := model{ctx: runCtx, backend: backend, editorOptions: options, workDir: workDir, initialID: sessionID, input: input, loading: true, status: "正在读取会话…"}
	m.newSession = sessionID == ""
	m.preferOfflineDemo = options.PreferOfflineDemo
	m.demoAllowed = m.preferOfflineDemo
	m.requireModelChoice = options.RequireModelChoice
	program := tea.NewProgram(&m, tea.WithContext(runCtx), tea.WithAltScreen())
	_, err := program.Run()
	if err != nil {
		return fmt.Errorf("run TUI: %w", err)
	}
	if m.cancelWatch != nil {
		m.cancelWatch()
	}
	return nil
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(textinput.Blink, m.loadSession(m.initialID, m.initialID == ""))
}

func (m *model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if handled, cmd := m.updateWorkflowMessage(message); handled {
		return m, cmd
	}
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.Width = max(1, msg.Width-4)
		if m.runtimeModelSetup != nil {
			m.runtimeModelSetup.input.Width = max(1, min(68, msg.Width-8))
		}
		m.modalInput.Width = max(1, min(68, msg.Width-8))
		m.syncViewport()
		return m, nil
	case loadedMsg:
		return m, m.handleLoaded(msg)
	case actionMsg:
		return m, m.finishWrite(msg)
	case refreshMsg:
		return m, m.handleRefresh(msg)
	case sessionsMsg:
		return m, m.handleSessions(msg)
	case runtimeSettingsMsg:
		return m, m.handleRuntimeSettings(msg)
	case failureMsg:
		return m, m.finishFailure(msg)
	case streamMsg:
		return m, m.handleStream(msg)
	case streamClosedMsg:
		if msg.generation != m.generation || msg.sessionID != m.state.ID {
			return m, nil
		}
		m.clearOutput(false)
		m.status = "事件订阅已关闭"
		m.syncViewport()
		return m, nil
	case tea.KeyMsg:
		return m, m.handleKey(msg)
	}
	return m, m.updateInput(message)
}

func (m *model) logOperation(operation string, err error) {
	logger := m.editorOptions.Logger
	if logger == nil {
		return
	}
	mode := "local"
	if _, remote := m.backend.(*HTTPBackend); remote {
		mode = "remote"
	}
	if err == nil {
		logger.Info("jig tui operation", "mode", mode, "operation", operation, "status", "ok")
		return
	}
	code := "operation_failed"
	var apiError *httpAPIError
	if errors.As(err, &apiError) {
		switch apiError.Code {
		case "invalid_request", "not_found", "conflict", "pending_confirmation", "invalid_plan", "execution_error", "internal_error":
			code = apiError.Code
		}
	}
	logger.Warn("jig tui operation", "mode", mode, "operation", operation, "status", "error", "error_code", code)
}

func hasRecovery(options []string, want string) bool {
	for _, option := range options {
		if option == want {
			return true
		}
	}
	return false
}
