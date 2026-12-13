package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) closeModal() {
	if m.page == pageHelp && m.previousPage == pageSettings {
		m.page = pageSettings
		m.modalScroll = 0
		return
	}
	m.page = m.modalBasePage
	m.navFocused = m.modalBaseNavFocused
	m.settingsModel.cancelRead()
	if m.navFocused {
		m.input.Blur()
	} else {
		m.input.Focus()
	}
	m.syncViewport()
}

func (m *model) updateModalKey(key tea.KeyMsg) tea.Cmd {
	switch key.Type {
	case tea.KeyEsc:
		m.closeModal()
		return nil
	case tea.KeyTab, tea.KeyShiftTab:
		if m.page == pageSettings {
			m.modalScrollFocused = !m.modalScrollFocused
			if m.modalScrollFocused {
				m.modalInput.Blur()
			} else {
				return m.modalInput.Focus()
			}
		}
		return nil
	case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown:
		delta := 1
		if key.Type == tea.KeyPgUp || key.Type == tea.KeyPgDown {
			delta = max(1, m.height-6)
		}
		if key.Type == tea.KeyUp || key.Type == tea.KeyPgUp {
			delta = -delta
		}
		m.modalScroll = max(0, m.modalScroll+delta)
		return nil
	}
	if m.page != pageSettings || m.modalScrollFocused {
		return nil
	}
	if key.Type == tea.KeyEnter {
		text := strings.TrimSpace(m.modalInput.Value())
		m.modalInput.Reset()
		if text == "" {
			return nil
		}
		if !strings.HasPrefix(text, "/settings") {
			m.status = "设置窗口请输入 /settings 命令"
			return nil
		}
		return m.submit(text)
	}
	var cmd tea.Cmd
	m.modalInput, cmd = m.modalInput.Update(key)
	return cmd
}

func (m *model) modalView(background string) string {
	width, height := m.width, m.height
	if width <= 0 || height <= 0 {
		width, height = 80, 24
	}
	boxWidth := max(1, min(72, width-2))
	innerWidth := max(1, boxWidth-4)
	title := "帮助"
	var content []string
	footer := "Esc 关闭 · ↑↓/PgUp/PgDn 滚动"
	if m.page == pageSettings {
		title = "设置"
		content = m.settingsModel.View()
		if m.status != "" {
			content = append(content, m.status)
		}
		footer = "Esc 关闭 · Tab 切换焦点 · ↑↓ 滚动"
	}
	if m.page == pagePalette {
		title = builtins.title(pagePalette)
		content = m.paletteLines()
		footer = "↑↓ 选择 · Enter 填入 · Esc 取消"
	}
	if m.page == pageHelp {
		content = m.pageContent()
	}
	if m.runtimeModelSetup != nil {
		form := m.runtimeModelSetup
		title = "Jig · 模型配置"
		content = []string{"只填写凭据环境变量名"}
		if form.diagnostic != "" {
			content = append(content, form.diagnostic)
		}
		if form.done {
			content = append(content, "正在校验并保存模型设置…")
		} else {
			content = append(content, setupLabels[form.step-1], form.input.View())
		}
		footer = "Esc 取消 · Enter 继续 · Shift+Tab 上一项"
	}
	var wrapped []string
	for _, line := range content {
		wrapped = append(wrapped, strings.Split(ansi.Hardwrap(line, innerWidth, true), "\n")...)
	}
	reserved := 3
	if m.page == pageSettings && m.runtimeModelSetup == nil {
		reserved++
	}
	available := max(1, height-reserved-2)
	if len(wrapped) > available {
		if m.runtimeModelSetup != nil {
			m.modalScroll = len(wrapped) - available
		} else {
			m.modalScroll = min(m.modalScroll, len(wrapped)-available)
		}
		wrapped = wrapped[m.modalScroll : m.modalScroll+available]
	}
	lines := []string{"┌" + strings.Repeat("─", max(0, boxWidth-2)) + "┐"}
	line := func(value string) string {
		value = ansi.Truncate(value, innerWidth, "")
		return "│ " + value + strings.Repeat(" ", max(0, innerWidth-lipgloss.Width(value))) + " │"
	}
	lines = append(lines, line(title))
	for _, value := range wrapped {
		lines = append(lines, line(value))
	}
	if m.page == pageSettings && m.runtimeModelSetup == nil {
		lines = append(lines, line(m.modalInput.View()))
	}
	lines = append(lines, line(footer), "└"+strings.Repeat("─", max(0, boxWidth-2))+"┘")
	if len(lines) > height {
		lines = lines[:height]
	}
	base := strings.Split(background, "\n")
	for len(base) < height {
		base = append(base, "")
	}
	base = base[:height]
	left := max(0, (width-boxWidth)/2)
	top := max(0, (height-len(lines))/2)
	for i, overlay := range lines {
		under := base[top+i]
		prefix := ansi.Cut(under, 0, left)
		prefix += strings.Repeat(" ", max(0, left-lipgloss.Width(prefix)))
		suffix := ansi.Cut(under, left+boxWidth, width)
		base[top+i] = ansi.Truncate(prefix+overlay+suffix, width, "")
	}
	return strings.Join(base, "\n")
}
