package tui

import "github.com/charmbracelet/x/ansi"

// Preserve the current field and selection even when the dialog is short.
func (m *setupModel) dialogLines(width, rows int) ([]string, string) {
	const back = "Esc 返回"
	switch {
	case m.done:
		return []string{"正在校验并保存模型设置…"}, "请稍候"
	case m.modelLoading:
		return []string{"正在测试连接…"}, "Esc 取消读取"
	case m.modelPicker:
		lines := []string{}
		start := max(0, m.modelIndex-rows+1)
		for i := start; i < min(start+rows, len(m.models)); i++ {
			prefix := "  "
			if i == m.modelIndex {
				prefix = "› "
			}
			lines = append(lines, ansi.Truncate(prefix+m.models[i], width, "…"))
		}
		return lines, "↑↓ 选择 · Enter 确认 · Esc 手填"
	case m.credentialChoice:
		return []string{m.diagnostic, "1 本次输入 · 2 输入并保存", "3 复用系统 Key · 4 删除系统 Key", "5 环境变量 · 6 无鉴权"}, back
	case m.credentialInput != "":
		return []string{m.diagnostic, "Key 输入（掩码）", m.input.View()}, "Enter 暂存 · Esc 取消"
	}
	footer := "Enter 继续 · Shift+Tab 上一项 · Esc 取消"
	field := m.input.View()
	if m.step == 3 {
		footer = "Ctrl+K 凭据选项 · Enter 继续 · Esc 取消"
		if m.credentialRef != "" {
			field = "已选择：" + m.currentCredentialSource()
		}
	}
	lines := []string{"Ctrl+T 测试连接并选择模型"}
	if m.diagnostic != "" {
		lines = append(lines, m.diagnostic)
	}
	if m.pendingCredential == "delete" {
		lines = append(lines, "确认后删除此地址的系统 Key")
	}
	if m.pendingCredential == "save" {
		lines = append(lines, "确认后保存或替换此地址的系统 Key")
	}
	return append(lines, setupLabels[m.step-1], field), footer
}
