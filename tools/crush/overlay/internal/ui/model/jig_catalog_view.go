package model

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func (c *jigCatalog) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	d := c.ui.com.Styles.Dialog
	frame := d.View
	w := max(1, min(88, area.Dx()-frame.GetHorizontalFrameSize()-2))
	h := max(1, min(24, area.Dy()-frame.GetVerticalFrameSize()-4))
	title, body := "选择工作流", ""
	var cur *tea.Cursor
	if c.editing {
		title = "定义工作流 · Ctrl+T 校验 · Ctrl+S 发布 · Esc 返回"
		if c.ready {
			c.editor.SetWidth(w)
			c.editor.SetHeight(h)
			body = c.editor.View()
			cur = c.editor.Cursor()
			if cur != nil {
				cur.X += frame.GetBorderLeftSize() + frame.GetPaddingLeft()
				cur.Y += frame.GetBorderTopSize() + frame.GetPaddingTop() + 1
			}
		}
	} else if c.ready {
		first := max(0, c.index-h+1)
		var lines []string
		for i := first; i < min(first+h, len(c.items)); i++ {
			item := c.items[i]
			line := ansi.Truncate(strings.TrimSpace(shortVersion(item.Version)+"  "+jigClean(item.Label)), max(1, w-2), "…")
			if i == c.index {
				line = d.TitleAccent.UnsetPadding().Render("› " + line)
			} else {
				line = "  " + line
			}
			lines = append(lines, line)
		}
		body = strings.Join(lines, "\n")
	}
	view := frame.Width(w + frame.GetHorizontalFrameSize()).Render(d.Title.UnsetPadding().Render(ansi.Truncate(title, w, "…")) + "\n" + body + "\n" + ansi.Truncate(jigClean(c.note), w, "…"))
	dialog.DrawCenterCursor(scr, area, view, cur)
	return cur
}
