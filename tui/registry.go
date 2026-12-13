package tui

import (
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type commandEntry struct {
	requiresModelChoice bool
	name, label         string
	run                 func(*model, string, []string) tea.Cmd
}

type pageEntry struct {
	id       page
	label    string
	shortcut tea.KeyType
}

type registry struct {
	pages    []pageEntry
	commands []commandEntry
}

func newRegistry(pages []pageEntry, commands []commandEntry) registry {
	seen := map[string]bool{}
	claim := func(key string) {
		if seen[key] {
			panic(fmt.Sprintf("duplicate TUI registration: %s", key))
		}
		seen[key] = true
	}
	for _, p := range pages {
		claim(fmt.Sprint("page:", p.id))
		if p.shortcut != 0 {
			claim(fmt.Sprint("shortcut:", p.shortcut))
		}
	}
	for _, c := range commands {
		claim(c.name)
	}
	return registry{pages, commands}
}

var builtins registry

func init() {
	builtins = newRegistry([]pageEntry{
		{pageHome, "首页", 0},
		{pageSessions, "会话", 0},
		{pageWorkflow, "工作流", 0},
		{pageSettings, "设置", 0},
		{pageHelp, "帮助", tea.KeyF1},
		{pagePalette, "命令面板", tea.KeyCtrlP},
	}, []commandEntry{
		{true, "/run", "运行", simpleAction((*model).advanceSession)},
		{true, "/continue", "继续", simpleAction((*model).advanceSession)},
		{true, "/task", "提交任务", (*model).submitTask},
		{true, "/add", "追加任务", (*model).submitTask},
		{false, "/new", "新建会话", simpleAction((*model).createSession)},
		{false, "/switch", "切换会话", fieldAction((*model).switchSession)},
		{false, "/open", "打开会话", fieldAction((*model).switchSession)},
		{true, "/retry", "重试", fieldAction((*model).retryAction)},
		{true, "/confirm", "确认结果", (*model).confirmAction},
		{false, "/sessions", "会话列表", fieldAction((*model).browseSessions)},
		{false, "/find", "搜索会话", func(m *model, text string, fields []string) tea.Cmd {
			return m.loadSessions("find", strings.TrimSpace(strings.TrimPrefix(text, fields[0])))
		}},
		{false, "/workflow", "工作流", (*model).submitWorkflow},
		{false, "/settings", "设置", func(m *model, text string, _ []string) tea.Cmd { return m.submitSettings(text) }},
		{false, "/history", "刷新历史", simpleAction(func(m *model) tea.Cmd {
			if m.state.ID == "" {
				m.status = "当前没有可刷新的会话历史"
				return nil
			}
			return m.openSession(m.state.ID)
		})},
		{false, "/status", "核对状态", fieldAction((*model).checkStatus)},
		{true, "/failure", "失败诊断", simpleAction(func(m *model) tea.Cmd {
			if m.requireRefresh {
				return m.refresh()
			}
			return m.failure()
		})},
		{false, "/help", "帮助", simpleAction(func(m *model) tea.Cmd { m.showHelp(); return nil })},
		{false, "/demo", "离线演示", modelChoice},
		{false, "/model", "确认模型", modelChoice},
		{false, "/latest", "定位最新消息", simpleAction(func(m *model) tea.Cmd { m.viewport.GotoBottom(); return nil })},
	})
}

func simpleAction(f func(*model) tea.Cmd) func(*model, string, []string) tea.Cmd {
	return func(m *model, _ string, _ []string) tea.Cmd { return f(m) }
}
func fieldAction(f func(*model, []string) tea.Cmd) func(*model, string, []string) tea.Cmd {
	return func(m *model, _ string, fields []string) tea.Cmd { return f(m, fields) }
}

func modelChoice(m *model, _ string, fields []string) tea.Cmd {
	m.handleModelChoice(fields)
	return nil
}

func (r registry) matches(query string, backend Backend) []commandEntry {
	var result []commandEntry
	query = strings.ToLower(strings.TrimSpace(query))
	for _, c := range r.commands {
		if backend != nil {
			if _, ok := backend.(SessionLister); !ok && (c.name == "/find" || c.name == "/sessions") {
				continue
			}
		}
		if strings.Contains(c.name+" "+c.label, query) {
			result = append(result, c)
		}
	}
	return result
}

func (r registry) shortcutHint(id page, gap, label string) string {
	for _, entry := range r.pages {
		if entry.id == id && entry.shortcut != 0 {
			key := strings.ToUpper(entry.shortcut.String())
			return " · " + strings.Replace(key, "CTRL+", "Ctrl+", 1) + gap + label
		}
	}
	return ""
}

func (r registry) title(id page) string {
	for _, p := range r.pages {
		if id == p.id {
			return p.label
		}
	}
	return "首页"
}

func (m *model) paletteKey(key tea.KeyMsg) tea.Cmd {
	matches := builtins.matches(m.modalInput.Value(), m.backend)
	switch key.Type {
	case tea.KeyEsc:
		m.closeModal()
	case tea.KeyUp, tea.KeyDown:
		if len(matches) > 0 {
			delta := 1
			if key.Type == tea.KeyUp {
				delta = -1
			}
			m.modalScroll = (m.modalScroll + len(matches) + delta) % len(matches)
		}
	case tea.KeyEnter:
		if len(matches) == 0 {
			return nil
		}
		selected := matches[m.modalScroll%len(matches)]
		m.closeModal()
		m.input.SetValue(selected.name + " ")
		m.input.CursorEnd()
		m.commandHint = commandHint{}
		m.syncViewport()
	default:
		m.modalScroll = 0
		var cmd tea.Cmd
		m.modalInput, cmd = m.modalInput.Update(key)
		return cmd
	}
	return nil
}

func (m *model) paletteLines() []string {
	lines := []string{m.modalInput.View()}
	matches := builtins.matches(m.modalInput.Value(), m.backend)
	if len(matches) == 0 {
		return append(lines, "无匹配命令")
	}
	selected := m.modalScroll % len(matches)
	count := min(len(matches), max(1, m.height-6))
	start := max(0, selected-count+1)
	for i := start; i < start+count; i++ {
		item := matches[i]
		label := "  " + item.name + " · " + item.label
		if i == selected {
			label = activeStyle.Render("› " + strings.TrimSpace(label))
		}
		lines = append(lines, ansi.Truncate(label, max(1, min(68, m.width-6)), "…"))
	}
	return lines
}
