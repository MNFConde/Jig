package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (m *model) submitWorkflow(text string, fields []string) tea.Cmd {
	m.setPage(pageWorkflow)
	if len(fields) == 1 {
		return m.refreshActiveWorkflow()
	}
	switch fields[1] {
	case "active", "refresh":
		if len(fields) != 2 {
			m.status = "用法：/workflow refresh"
			return nil
		}
		return m.refreshActiveWorkflow()
	case "load":
		path, err := workflowPathArgument(strings.TrimSpace(strings.TrimPrefix(text, "/workflow load")))
		if err != nil {
			m.status = err.Error()
			return nil
		}
		return m.loadWorkflowDraft(path)
	case "use":
		if len(fields) != 3 {
			m.status = "用法：/workflow use active|session"
			return nil
		}
		m.copyWorkflowToDraft(fields[2])
		m.syncViewport()
		return nil
	case "validate", "publish":
		if len(fields) != 2 {
			m.status = "用法：/workflow validate|publish"
			return nil
		}
		return m.runWorkflowOperation(fields[1])
	case "set":
		path, value, err := workflowSetArguments(text)
		if err != nil {
			m.status = err.Error()
			return nil
		}
		if err := m.editWorkflowDraft(path, value); err != nil {
			m.status = "工作流编辑失败；草稿未改变：" + err.Error()
			m.syncViewport()
		}
		return nil
	case "save":
		path, err := workflowPathArgument(strings.TrimSpace(strings.TrimPrefix(text, "/workflow save")))
		if err != nil {
			m.status = err.Error()
			return nil
		}
		return m.saveWorkflowDraft(path)
	case "editor":
		if len(fields) == 2 {
			return m.startWorkflowEditor()
		}
		if len(fields) == 3 && fields[2] == "returned" {
			return m.workflowEditorReturnedCommand()
		}
		if len(fields) == 4 && fields[2] == "confirm" && fields[3] == "same-store" {
			return m.confirmWorkflowEditorURL()
		}
		m.status = "用法：/workflow editor [confirm same-store|returned]"
		return nil
	case "discard":
		if len(fields) != 2 {
			m.status = "用法：/workflow discard"
			return nil
		}
		if m.workflowBusy {
			m.status = "工作流操作正在进行，暂不能丢弃草稿"
			return nil
		}
		m.workflowDraft = nil
		m.workflowDraftSource = ""
		m.workflowDraftVersion = ""
		m.workflowValidatedVersion = ""
		m.workflowDiagnostic = ""
		m.workflowDraftDirty = false
		m.exitPending = false
		m.status = "已显式丢弃工作流草稿"
		m.syncViewport()
		return nil
	default:
		m.status = "用法：/workflow [refresh|load PATH|use active|session|set PATH JSON_VALUE|save PATH|validate|publish|editor|discard]"
		return nil
	}
}
