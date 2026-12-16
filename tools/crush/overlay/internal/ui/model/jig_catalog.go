package model

import (
	"encoding/json"
	"net/url"
	"os"
	"strings"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/jigwire"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

type jigDefinition struct {
	Version string `json:"workflow_id"`
	Label   string
}

type jigCatalog struct {
	ui                      *UI
	selections              map[string]jigDefinition
	drafts                  map[string]string
	editor                  textarea.Model
	items                   []jigDefinition
	key, base, note         string
	editing, loading, ready bool
	index                   int
	seq                     uint64
}

type jigCatalogResult struct {
	target          *jigCatalog
	seq             uint64
	op, base, draft string
	err             error
	Workflows       []jigDefinition
	Version         string `json:"workflow_version"`
}

func (m *UI) jigChat() string {
	if m.session != nil {
		return m.session.ID
	}
	return ""
}
func (m *UI) jigHint() string {
	hint := m.jig.hint()
	if c := m.jig.catalog; c != nil {
		if item := c.selections[m.jigChat()]; item.Version != "" {
			return strings.TrimSpace("Jig " + shortVersion(item.Version) + " " + strings.TrimPrefix(hint, "Jig "))
		}
	}
	return hint
}
func shortVersion(v string) string {
	v = strings.TrimPrefix(v, "sha256:")
	return v[:min(10, len(v))]
}

func (m *UI) openCatalog(edit bool) tea.Cmd {
	p := &m.jig
	if p.catalog == nil {
		c := &jigCatalog{ui: m, selections: make(map[string]jigDefinition), drafts: make(map[string]string)}
		p.catalog = c
		p.selected = func() string { return c.selections[m.jigChat()].Version }
	}
	c := p.catalog
	c.key = m.jigChat()
	c.base = c.selections[c.key].Version
	c.editing, c.ready, c.index, c.note = edit, false, 0, ""
	m.dialog.OpenDialog(c)
	if edit {
		c.editor = textarea.New()
		c.editor.SetStyles(m.com.Styles.Editor.Textarea)
		c.editor.CharLimit = -1
		c.editor.MaxHeight = 0
		c.editor.ShowLineNumbers = false
		c.editor.SetVirtualCursor(false)
		c.editor.Focus()
		return c.request("read")
	}
	return c.request("list")
}

func (c *jigCatalog) ID() string { return "jig-catalog" }

func (c *jigCatalog) request(op string) tea.Cmd {
	c.seq++
	c.loading, c.note = true, "加载中…"
	r := jigCatalogResult{target: c, seq: c.seq, op: op, base: c.base}
	state, dir := os.Getenv("JIG_HOST_STATE"), c.ui.com.Workspace.WorkingDir()
	if op == "validate" || op == "publish" {
		r.draft = c.editor.Value()
		c.drafts[c.base] = r.draft
	}
	return func() tea.Msg {
		client, err := jigwire.Connect(state, dir)
		if err == nil {
			err = r.execute(client)
		}
		r.err = err
		return r
	}
}

func (r *jigCatalogResult) execute(client *jigwire.Client) error {
	path := "/v1/workflows"
	query := "?workspace_id=" + client.WorkspaceID
	switch r.op {
	case "list":
		return client.Do("GET", path+query, nil, r)
	case "read":
		if r.base == "" {
			r.base = client.WorkflowID
		}
		var raw json.RawMessage
		if err := client.Do("GET", path+query+"&workflow_id="+url.QueryEscape(r.base), nil, &raw); err != nil {
			return err
		}
		data, err := json.MarshalIndent(raw, "", "  ")
		r.draft = string(data)
		return err
	default:
		return client.Do("POST", path+"/"+r.op+query, json.RawMessage(r.draft), r)
	}
}

func (c *jigCatalog) receive(r jigCatalogResult) {
	if r.seq != c.seq {
		return
	}
	c.loading = false
	if r.err != nil {
		c.note = "失败 · " + r.err.Error() + " · Ctrl+R 重载"
		if r.op == "validate" || r.op == "publish" {
			switch {
			case !json.Valid([]byte(r.draft)):
				c.note = "失败 · JSON 格式有误，修改后重试"
			case strings.Contains(r.err.Error(), "HTTP 400"):
				c.note = "失败 · 请检查工作流结构、命令权限和写入节点"
			default:
				c.note = "失败 · " + r.err.Error() + " · 草稿已保留，可重试"
			}
		}
		return
	}
	c.ready = true
	switch r.op {
	case "list":
		c.items = append([]jigDefinition{{Label: "解除选择"}}, r.Workflows...)
		for i, item := range c.items {
			if item.Version == c.base {
				c.index = i
			}
		}
		c.note = "↑↓ 选择 · Enter 确认 · Esc 返回"
	case "read":
		c.base = r.base
		if draft, ok := c.drafts[c.base]; ok {
			r.draft = draft
		}
		c.editor.SetValue(r.draft)
		c.editor.MoveToBegin()
		c.note = "基于 " + shortVersion(c.base)
	case "validate":
		c.note = "校验通过 · " + shortVersion(r.Version)
	case "publish":
		delete(c.drafts, c.base)
		c.base = r.Version
		c.note = "已发布 " + shortVersion(r.Version) + " · 从选择工作流启用"
	}
}

func (c *jigCatalog) HandleMsg(msg tea.Msg) dialog.Action {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "esc":
			if c.editing && c.ready {
				c.drafts[c.base] = c.editor.Value()
			}
			return dialog.ActionClose{}
		case "ctrl+r":
			if c.loading {
				return nil
			}
			if c.editing {
				if c.ready {
					c.drafts[c.base] = c.editor.Value()
				}
				return dialog.ActionCmd{Cmd: c.request("read")}
			}
			return dialog.ActionCmd{Cmd: c.request("list")}
		}
		if !c.ready || c.loading {
			return nil
		}
		if !c.editing {
			switch k.String() {
			case "up":
				c.index = max(0, c.index-1)
			case "down":
				c.index = min(len(c.items)-1, c.index+1)
			case "enter":
				c.selections[c.key] = c.items[c.index]
				return dialog.ActionClose{}
			}
			return nil
		}
		switch k.String() {
		case "ctrl+s":
			return dialog.ActionCmd{Cmd: c.request("publish")}
		case "ctrl+t":
			return dialog.ActionCmd{Cmd: c.request("validate")}
		}
	}
	if c.editing && c.ready && !c.loading {
		var cmd tea.Cmd
		c.editor, cmd = c.editor.Update(msg)
		return dialog.ActionCmd{Cmd: cmd}
	}
	return nil
}
