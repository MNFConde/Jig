package tui

import (
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	"jig/session"
	"jig/workflow"
)

type settingsModel struct {
	runtimeSettings           RuntimeSettings
	runtimeSettingsLoaded     bool
	runtimeSettingsLoading    bool
	runtimeSettingsBusy       bool
	runtimeSettingsError      string
	runtimeSettingsGeneration uint64
	runtimeModelPendingInput  string
	runtimeModelSetup         *setupModel
}

type sessionListModel struct {
	sessions     []session.SessionSummary
	sessionNext  string
	sessionPages []string
	sessionIndex int
	sessionBusy  bool
}

type workflowModel struct {
	activeWorkflow           workflow.Definition
	activeWorkflowLoaded     bool
	activeWorkflowLoading    bool
	activeWorkflowRequest    uint64
	activeWorkflowError      string
	workflowDraft            []byte
	workflowDraftSource      string
	workflowDraftVersion     string
	workflowValidatedVersion string
	workflowDiagnostic       string
	workflowBusy             bool
	workflowDraftDirty       bool
	workflowEditorStarting   bool
	workflowEditor           *EditorHandle
	workflowEditorReturned   bool
	workflowEditorConfirmURL bool
	workflowRemoteEditorOpen bool
}

type dialogModel struct {
	modalBasePage       page
	modalBaseNavFocused bool
	modalInput          textinput.Model
	modalScroll         int
	modalScrollFocused  bool
}

type historyModel struct {
	sessionID   string
	currentPage page
	viewport    viewport.Model
}
