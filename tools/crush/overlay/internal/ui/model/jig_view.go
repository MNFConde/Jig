package model

import (
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func jigClean(v string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, v)
}
func (s jigStatus) summary() string {
	label := "● " + s.Status
	switch {
	case s.Prompt != nil:
		label = "◆ " + s.Prompt.Kind
	case len(s.Pending) > 0:
		label = "! Check result"
	case s.Active:
		label = "▶ Running"
	case s.Status == "paused":
		label = "Ⅱ Paused"
	case s.Status == "completed":
		label = "✓ Completed"
	}
	if len(s.Steps) > 0 {
		label = fmt.Sprintf("%d/%d · %s", s.Step, len(s.Steps), label)
	}
	return jigClean(label)
}
func (p *jigPanel) hint() string {
	switch {
	case p.fault != "":
		return "Jig · offline"
	case p.busy:
		return "Jig · sending…"
	case p.status.ID == "":
		return ""
	}
	v := "Jig " + p.status.summary()
	for _, e := range p.sessions {
		if e.Pending && e.ID != p.status.ID {
			return v + " · ◆ " + ansi.Truncate(jigClean(e.Task), 14, "…")
		}
	}
	return v
}

func jigWrap(prefix, continuation, value string, width int) []string {
	var lines []string
	for _, line := range strings.Split(value, "\n") {
		lines = append(lines, strings.Split(ansi.Wrap(jigClean(line), max(1, width-ansi.StringWidth(prefix)), ""), "\n")...)
	}
	for i, v := range lines {
		if i == 0 {
			lines[i] = prefix + v
		} else {
			lines[i] = continuation + v
		}
	}
	return lines
}
func (p *jigPanel) rows(width int) []string {
	d := p.com.Styles.Dialog
	s := p.status
	var rows []string
	add := func(style lipgloss.Style, prefix, indent, text string) {
		for _, v := range jigWrap(prefix, indent, text, width) {
			rows = append(rows, style.UnsetPadding().Margin(0).Render(v))
		}
	}
	dim, normal, focus := d.SecondaryText, d.PrimaryText, d.TitleAccent
	if p.approvalOnly {
		add(focus, "", "", "Jig "+shortVersion(s.ID)+" · "+s.Task)
		add(normal, "", "", s.Prompt.Text)
		add(dim, "", "", "Workspace · "+p.com.Workspace.WorkingDir())
		return rows
	}
	if p.fault != "" {
		add(d.TitleError, "", "", "! "+p.fault)
	}
	if p.notice != "" {
		add(normal, "", "", p.notice)
	}
	if p.fault != "" {
		return rows
	}
	if !p.loaded {
		return append(rows, dim.Render("Connecting…"))
	}
	if p.mode == "start" {
		add(focus, "", "", "New workflow")
		add(dim, "", "", "Workspace · "+p.com.Workspace.WorkingDir())
		return rows
	}
	pos := 1
	for i, e := range p.sessions {
		if e.ID == s.ID {
			pos = i + 1
		}
	}
	if len(p.sessions) > 1 {
		label := fmt.Sprintf("Run %d of %d · Ctrl+←/→ to switch", pos, len(p.sessions))
		if p.nextPending() != "" {
			label += " · Ctrl+↓ pending"
		}
		add(dim, "", "", label)
	}
	add(focus, "", "", s.summary()+" · "+s.Node)
	if p.typed {
		add(dim, "", "", "Jig status "+s.ID)
		add(dim, "", "", fmt.Sprintf("%s · active=%t", s.Status, s.Active))
		if s.Prompt != nil {
			add(dim, "", "", s.Prompt.Kind+" "+s.Prompt.ID)
		}
	}
	task := s.Task
	if s.Prompt != nil {
		task = ansi.Truncate(jigClean(task), max(1, width-3), "…")
	}
	add(normal, "", "  ", "◈ "+task)
	if p.mode == "retry" && len(s.Pending) > 0 {
		add(d.TitleError, "! ", "  ", "Retry "+s.Pending[0]+" only if it did not run. This may repeat side effects.")
	}
	if p.mode == "confirm" && len(s.Pending) > 0 {
		add(focus, "", "  ", "Confirm verified result for "+s.Pending[0])
	}
	steps := s.Steps
	if len(steps) == 0 {
		steps = []string{"Workflow"}
	}
	current := min(max(1, s.Step), len(steps))
	if p.folded && current > 1 {
		add(dim, "├─ ", "│  ", fmt.Sprintf("✓ %d completed · Ctrl+O to expand", current-1))
	}
	for i, name := range steps {
		if p.folded && i+1 < current {
			continue
		}
		branch, indent := "├─ ", "│  "
		if i == len(steps)-1 {
			branch, indent = "└─ ", "   "
		}
		label := fmt.Sprintf("%d  %s", i+1, name)
		if i+1 != current {
			symbol := "○ "
			if i+1 < current {
				symbol = "✓ "
			}
			add(dim, branch, indent, symbol+label)
			continue
		}
		symbol := "▶ "
		if s.Status == "completed" {
			symbol = "✓ "
		}
		add(focus, branch, indent, symbol+label)
		node := s.Node
		if node == "" {
			node = "Preparing"
		}
		add(normal, indent+"└─ ", indent+"   ", node)
		var details []string
		if s.Prompt != nil {
			details = append(details, "◆ "+s.Prompt.Text)
			if s.Prompt.Kind == "approval" {
				details = append(details, "In "+p.com.Workspace.WorkingDir())
			}
		}
		if s.Diagnostic != "" {
			details = append(details, "! "+s.Diagnostic)
		}
		if len(s.Pending) > 0 {
			details = append(details, "! Verify before confirm or retry · "+strings.Join(s.Pending, ", ")+" · "+s.Observation)
		}
		if s.Verification != "" {
			details = append(details, "Last check · "+s.Verification)
		}
		if len(details) == 0 {
			details = append(details, s.Status)
		}
		for j, v := range details {
			a, b := indent+"   ├─ ", indent+"   │  "
			if j == len(details)-1 {
				a, b = indent+"   └─ ", indent+"      "
			}
			style := normal
			if strings.HasPrefix(v, "!") {
				style = d.TitleError
			} else if strings.HasPrefix(v, "◆") {
				style = focus
			}
			add(style, a, b, v)
		}
	}
	if p.typed {
		add(dim, "", "", "Workspace · "+p.com.Workspace.WorkingDir())
		add(dim, "", "", "Workflow · "+s.Workflow)
	}
	return rows
}

func (p *jigPanel) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := p.com.Styles
	d := t.Dialog
	frame, content := d.View, d.Arguments.Content
	w := max(1, min(72, area.Dx()-frame.GetHorizontalFrameSize()-content.GetHorizontalFrameSize()-2))
	name := "Jig Workflow"
	if p.approvalOnly {
		name = "Jig · 一次性审批"
	}
	title := d.Title.Render(common.DialogTitle(t, name, w, d.TitleGradFromColor, d.TitleGradToColor))
	help := dialog.JigHelp(t, p, w)
	rows := p.rows(w)
	var action string
	var cur *tea.Cursor
	switch {
	case p.busy:
		action = d.SecondaryText.Render("Sending…")
	case p.fault != "" || !p.loaded:
	case p.field():
		p.input.SetStyles(t.TextInput)
		p.input.Placeholder = map[string]string{"start": "Describe a task…", "answer": "Your answer…", "confirm": "Verified JSON result…"}[p.mode]
		p.input.SetWidth(max(1, w-lipgloss.Width(p.input.Prompt)-1))
		action = p.input.View()
		cur = p.input.Cursor()
	case len(p.options()) > 0:
		var buttons []string
		for i, label := range p.options() {
			buttons = append(buttons, common.Button(t, common.ButtonOpts{Text: label, Selected: i+1 == p.choice, Padding: 1}))
		}
		action = strings.Join(buttons, " ")
		if lipgloss.Width(action) > w {
			action = strings.Join(buttons, "\n")
		}
	}
	room := area.Dy() - frame.GetVerticalFrameSize() - content.GetVerticalFrameSize() - lipgloss.Height(title) - lipgloss.Height(help) - 2
	if action != "" {
		room -= lipgloss.Height(action) + 1
	}
	room = max(1, room)
	p.offset = min(p.offset, max(0, len(rows)-room))
	visible := rows[p.offset:min(len(rows), p.offset+room)]
	if len(rows) > room {
		counter := fmt.Sprintf("↑/↓ %d–%d/%d · ", p.offset+1, p.offset+len(visible), len(rows))
		if len(p.options()) > 0 && w < 62 {
			counter = "↑↓ "
		}
		help = d.SecondaryText.UnsetPadding().Render(counter) + dialog.JigHelp(t, p, max(1, w-lipgloss.Width(counter)))
	}
	body := strings.Join(visible, "\n")
	if action != "" {
		if cur != nil {
			cur.X += frame.GetBorderLeftSize() + frame.GetPaddingLeft() + content.GetPaddingLeft() + content.GetBorderLeftSize()
			cur.Y += frame.GetBorderTopSize() + frame.GetPaddingTop() + lipgloss.Height(title) + content.GetPaddingTop() + content.GetBorderTopSize() + lipgloss.Height(body) + 1
		}
		body += "\n\n" + action
	}
	view := frame.Render(lipgloss.JoinVertical(lipgloss.Left, title, content.Width(w+content.GetHorizontalFrameSize()).Render(body), help))
	dialog.DrawCenterCursor(scr, area, view, cur)
	return cur
}
