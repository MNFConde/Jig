package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

type page int

const (
	pageHome page = iota
	pageSessions
	pageWorkflow
	pageSettings
	pageHelp
	pagePalette
)

var navigationPages = []page{pageSessions, pageWorkflow, pageSettings}

func (m *model) handleKey(msg tea.KeyMsg) tea.Cmd {
	if msg.Type == tea.KeyCtrlC || (msg.Type == tea.KeyRunes && string(msg.Runes) == "\x03") {
		if m.runtimeModelSetup != nil {
			m.runtimeModelSetup.cancel()
			m.runtimeModelSetup = nil
		}
		if m.workflowDraftDirty && !m.exitPending {
			m.exitPending = true
			m.status = "工作流草稿有未保存修改；用 /workflow save PATH 保存或 /workflow discard 丢弃，再按 Ctrl+C 确认退出。"
			m.syncViewport()
			return m.input.Focus()
		}
		if m.cancelWatch != nil {
			m.cancelWatch()
		}
		m.stopRefresh()
		return tea.Quit
	}
	if form := m.runtimeModelSetup; form != nil {
		if form.done {
			return nil
		}
		if msg.Type == tea.KeyEsc && !form.modelLoading && !form.modelPicker && !form.credentialChoice && form.credentialInput == "" {
			form.cancel()
			m.runtimeModelSetup = nil
			m.status = "已取消模型配置"
			return m.modalInput.Focus()
		}
		_, cmd := form.Update(msg)
		if form.done {
			return m.updateRuntimeModel(form.result)
		}
		return cmd
	}
	if m.page == pagePalette {
		return m.paletteKey(msg)
	}
	for _, entry := range builtins.pages {
		if entry.shortcut == 0 || msg.Type != entry.shortcut {
			continue
		}
		switch entry.id {
		case pageHelp:
			m.showHelp()
			return nil
		case pagePalette:
			if m.page == pageSettings || m.page == pageHelp || m.navFocused || m.loading {
				return nil
			}
			m.modalBasePage = m.page
			m.modalBaseNavFocused = m.navFocused
			m.page = pagePalette
			m.modalScroll = 0
			m.modalInput = textinput.New()
			m.modalInput.Width = max(1, min(64, m.width-10))
			m.modalInput.Placeholder = "搜索命令"
			m.input.Blur()
			return m.modalInput.Focus()
		}
	}
	if m.page == pageHelp || m.page == pageSettings {
		return m.updateModalKey(msg)
	}
	if !m.navFocused && m.commandHintKey(msg) {
		m.syncViewport()
		return nil
	}
	if msg.Type == tea.KeyTab {
		m.navFocused = !m.navFocused
		if m.navFocused {
			m.input.Blur()
			m.syncViewport()
			return nil
		}
		m.syncViewport()
		return m.input.Focus()
	}
	if msg.Type == tea.KeyEsc {
		if m.page == pageHelp {
			m.setPage(m.previousPage)
			return m.input.Focus()
		} else if m.page != pageHome {
			m.setPage(pageHome)
		} else if m.navFocused {
			m.navFocused = false
			m.syncViewport()
			return m.input.Focus()
		} else {
			m.navFocused = true
			m.input.Blur()
			m.syncViewport()
		}
		return nil
	}
	if m.navFocused {
		if handled, cmd := m.handleNavigationKey(msg); handled {
			return cmd
		}
	}
	if m.loading && m.state.ID == "" {
		if msg.Type == tea.KeyEnter {
			m.status = "会话正在读取，请稍候"
		}
		return nil
	}
	if msg.Type == tea.KeyEnter {
		if m.loading {
			m.status = "会话正在读取，请稍候"
			return nil
		}
		text := strings.TrimSpace(m.input.Value())
		m.input.Reset()
		m.commandHint = commandHint{}
		m.input.Focus()
		m.exitPending = false
		if text == "" {
			if m.page == pageSessions && len(m.sessions) > 0 && m.sessionIndex < len(m.sessions) {
				return m.openSession(m.sessions[m.sessionIndex].ID)
			}
			if m.state.Status == "paused" && m.state.Clarification == nil {
				return m.submit("/continue")
			}
			return nil
		}
		return m.submit(text)
	}
	if msg.Type == tea.KeyUp || msg.Type == tea.KeyDown || msg.Type == tea.KeyPgUp || msg.Type == tea.KeyPgDown {
		if m.page == pageSessions && !m.navFocused && len(m.sessions) > 0 && (msg.Type == tea.KeyUp || msg.Type == tea.KeyDown) {
			if msg.Type == tea.KeyUp {
				m.sessionListModel.move(-1)
			} else {
				m.sessionListModel.move(1)
			}
			m.syncViewport()
			return nil
		}
		var cmd tea.Cmd
		cmd = m.historyModel.scroll(msg)
		return cmd
	}
	return m.updateInput(msg)
}

func (m *model) setPage(next page) {
	if next != pageSettings && m.runtimeModelPendingInput == "/settings model" {
		m.runtimeModelPendingInput = ""
	}
	if next == pageHelp {
		m.showHelp()
		return
	}
	if next == pageSettings {
		if m.page != pageSettings && m.page != pageHelp {
			m.modalBasePage = m.page
			m.modalBaseNavFocused = m.navFocused
		}
		m.page = pageSettings
		m.modalScroll = 0
		m.modalScrollFocused = false
		m.modalInput = textinput.New()
		m.modalInput.Prompt = "> "
		m.modalInput.Placeholder = "/settings model 或 /settings refresh"
		m.modalInput.CharLimit = 12000
		m.modalInput.Width = max(1, min(68, m.width-8))
		m.modalInput.Focus()
		return
	}
	m.page = next
	m.navFocused = false
	for i, item := range navigationPages {
		if item == next {
			m.navSelection = i
			break
		}
	}
	m.syncViewport()
}

func (m *model) showHelp() {
	if m.page != pageHelp {
		m.previousPage = m.page
		if m.page != pageSettings {
			m.modalBasePage = m.page
			m.modalBaseNavFocused = m.navFocused
		}
	}
	m.page = pageHelp
	m.modalScroll = 0
}

func (m *model) handleNavigationKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	switch msg.Type {
	case tea.KeyUp, tea.KeyLeft:
		m.navSelection = (m.navSelection + len(navigationPages) - 1) % len(navigationPages)
	case tea.KeyDown, tea.KeyRight:
		m.navSelection = (m.navSelection + 1) % len(navigationPages)
	case tea.KeyEnter:
		return true, m.enterPage()
	case tea.KeyRunes:
		if msg.Paste {
			return false, nil
		}
		switch string(msg.Runes) {
		case "1", "2", "3":
			m.navSelection = int(msg.Runes[0] - '1')
			return true, m.enterPage()
		case "h", "H", "0":
			m.setPage(pageHome)
			return true, m.input.Focus()
		case "?":
			m.showHelp()
			return true, m.input.Focus()
		default:
			return false, nil
		}
	default:
		return false, nil
	}
	m.syncViewport()
	return true, nil
}

func (m *model) enterPage() tea.Cmd {
	next := navigationPages[m.navSelection]
	m.setPage(next)
	switch next {
	case pageSessions:
		m.input.Focus()
		return m.loadSessions("first", "")
	case pageWorkflow:
		return tea.Batch(m.refreshActiveWorkflow(), m.input.Focus())
	default:
		return tea.Batch(m.refreshRuntimeSettings(), m.input.Focus())
	}
}
