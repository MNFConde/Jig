package tui

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// EditorHandle describes an independent editor process started by the CLI.
// Its server lifetime is governed by the browser's page leases, not by the TUI.
type EditorHandle struct {
	URL  string
	Done <-chan error
}

// EditorStarter starts the platform's supported local web editor, if any.
type EditorStarter func(context.Context) (EditorHandle, error)

// RunOptions supplies optional browser editing and operation logging.
type RunOptions struct {
	EditorURL          string
	StartEditor        EditorStarter
	OpenBrowser        func(string) error
	Logger             *slog.Logger
	PreferOfflineDemo  bool
	RequireModelChoice bool
}

func validateEditorURL(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	u, err := url.Parse(value)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || strings.Contains(value, "#") || (u.Path != "" && u.Path != "/") {
		return "", fmt.Errorf("editor URL must be an absolute HTTP(S) origin without credentials, path, query, or fragment")
	}
	host := u.Hostname()
	if !strings.EqualFold(host, "localhost") {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return "", fmt.Errorf("editor URL must use localhost or a loopback address (including an SSH-forwarded address)")
		}
	}
	return strings.TrimRight(value, "/"), nil
}

func (m *model) startWorkflowEditor() tea.Cmd {
	if m.workflowEditor != nil {
		m.status = "网页编辑器仍在运行：" + m.workflowEditor.URL
		m.syncViewport()
		return nil
	}
	if m.editorOptions.EditorURL != "" {
		if !m.workflowEditorConfirmURL {
			m.workflowEditorConfirmURL = true
			m.status = "连接用户提供的编辑器前，请确认它与当前 TUI 指向同一服务和数据库；确认后输入 /workflow editor confirm same-store。"
			m.syncViewport()
			return nil
		}
		m.status = "请用 /workflow editor confirm same-store 明确确认编辑器使用同一服务和数据库"
		m.syncViewport()
		return nil
	}
	if m.editorOptions.StartEditor == nil {
		m.status = "当前平台不提供本地网页编辑器；用 /workflow set ... 编辑终端 JSON 草稿，再校验和发布。"
		m.syncViewport()
		return nil
	}
	if m.workflowEditorStarting {
		m.status = "正在启动网页编辑器，请稍候"
		return nil
	}
	m.workflowEditorStarting = true
	m.status = "正在启动独立网页编辑器…"
	generation := m.generation
	return func() tea.Msg {
		handle, err := m.editorOptions.StartEditor(m.ctx)
		if err != nil {
			return editorStartMsg{generation: generation, err: err}
		}
		if strings.TrimSpace(handle.URL) == "" {
			return editorStartMsg{generation: generation, err: errors.New("编辑器启动适配未返回地址")}
		}
		var browserErr error
		if m.editorOptions.OpenBrowser == nil {
			browserErr = errors.New("未配置浏览器启动器")
		} else {
			browserErr = m.editorOptions.OpenBrowser(handle.URL)
		}
		return editorStartMsg{generation: generation, handle: handle, browserErr: browserErr}
	}
}

func (m *model) confirmWorkflowEditorURL() tea.Cmd {
	if !m.workflowEditorConfirmURL || strings.TrimSpace(m.editorOptions.EditorURL) == "" {
		m.status = "没有待确认的编辑器地址；用 /workflow editor 查看可用路径"
		m.syncViewport()
		return nil
	}
	url, err := validateEditorURL(m.editorOptions.EditorURL)
	if err != nil {
		m.workflowEditorConfirmURL = false
		m.status = "编辑器地址无效：" + err.Error()
		m.syncViewport()
		return nil
	}
	m.workflowEditorConfirmURL = false
	m.workflowRemoteEditorOpen = true
	m.status = "正在打开已确认的网页编辑器…"
	generation := m.generation
	return func() tea.Msg {
		if m.editorOptions.OpenBrowser == nil {
			return editorURLMsg{generation: generation, url: url, err: errors.New("未配置浏览器启动器")}
		}
		return editorURLMsg{generation: generation, url: url, err: m.editorOptions.OpenBrowser(url)}
	}
}

func (m *model) workflowEditorReturnedCommand() tea.Cmd {
	m.workflowEditorConfirmURL = false
	m.workflowRemoteEditorOpen = false
	m.workflowEditorReturned = true
	m.status = "已返回 TUI，正在刷新活跃工作流；现有草稿会保留"
	return m.refreshActiveWorkflow()
}

func waitEditor(ctx context.Context, handle EditorHandle, generation uint64) tea.Cmd {
	if handle.Done == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case err, ok := <-handle.Done:
			if !ok {
				err = nil
			}
			return editorDoneMsg{generation: generation, err: err}
		case <-ctx.Done():
			return nil
		}
	}
}

type editorStartMsg struct {
	generation uint64
	handle     EditorHandle
	err        error
	browserErr error
}

type editorDoneMsg struct {
	generation uint64
	err        error
}

type editorURLMsg struct {
	generation uint64
	url        string
	err        error
}
