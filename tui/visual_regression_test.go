package tui

// Visual baselines are JSON arrays so terminal padding stays out of git's
// trailing-whitespace checks. Update deliberately with:
// UPDATE_TUI_GOLDENS=1 go test ./tui -run '^TestTUIVisualRegressionBaselines$' -count=1

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"jig/session"
	"jig/workflow"
)

func TestTUIVisualRegressionBaselines(t *testing.T) {
	tests := []struct {
		name    string
		profile termenv.Profile
		model   *model
	}{
		{name: "home-80x24-ansi", profile: termenv.ANSI, model: visualSessionModel(80, 24)},
		{name: "home-cjk-50x10-plain", profile: termenv.Ascii, model: visualSessionModel(50, 10)},
		{name: "palette-cjk-50x10-ansi", profile: termenv.ANSI, model: visualPaletteModel(50, 10)},
		{name: "workflow-long-text-80x12-plain", profile: termenv.Ascii, model: visualWorkflowModel(80, 12)},
		{name: "settings-error-80x24-ansi", profile: termenv.ANSI, model: visualSettingsErrorModel(80, 24)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			withColorProfile(t, tc.profile)
			frame := tc.model.View()
			assertFrameBounds(t, frame, tc.model.width, tc.model.height)
			if tc.profile != termenv.Ascii && !strings.Contains(strings.Split(frame, "\n")[0], "\x1b[") {
				t.Fatal("colored snapshot title has no ANSI style sequence")
			}
			assertSnapshot(t, tc.name, frame)
		})
	}
}

func visualSessionModel(width, height int) *model {
	m := &model{}
	m.ctx = context.Background()
	m.backend = &testBackend{}
	m.input = textinput.New()
	m.input.Prompt = "> "
	m.input.Placeholder = "输入中文任务或 /continue"
	m.input.Focus()
	m.state = session.Session{
		ID: "session-zh-2048", Revision: 7, Status: "paused", WorkflowVersion: "workflow-cjk-v2",
		WorkDir: "/workspace/研究项目/非常长的工作目录名称",
	}
	m.definition = workflow.Definition{
		Version: "workflow-cjk-v2",
		Nodes: []workflow.Node{
			{ID: "plan", Kind: "plan", Prompt: "整理需求"},
			{ID: "inspect", Kind: "agent", Prompt: "调查资料"},
			{ID: "finish", Kind: "finish", Prompt: "完成并汇报"},
		},
		Edges: []workflow.Edge{{From: "plan", To: "inspect", When: "next"}, {From: "inspect", To: "finish", When: "done"}},
	}
	m.events = []session.Event{
		{Seq: 1, Type: "message", Data: []byte(`{"text":"请梳理工作区中的中文说明，并核对关键结果。"}`)},
		{Seq: 2, Type: "plan", NodeID: "plan", Data: []byte(`{"agent_response":"先读取资料，再检查总结是否完整。"}`)},
		{Seq: 3, Type: "phase", NodeID: "inspect", Data: []byte(`{"agent_response":"已找到需要复核的内容。"}`)},
	}
	m.log = []string{"已载入会话历史。", "当前步骤暂停，等待明确继续。"}
	m.status = "推进完成：paused（revision 7）"
	m.width, m.height = width, height
	m.syncViewport()
	m.input.SetValue("请继续核对这些结果")
	return m
}

func visualPaletteModel(width, height int) *model {
	m := visualSessionModel(width, height)
	m.page = pagePalette
	m.modalBasePage = pageHome
	m.modalInput = textinput.New()
	m.modalInput.Prompt = "> "
	m.modalInput.Placeholder = "搜索命令"
	m.modalInput.Width = max(1, min(64, width-10))
	m.modalInput.Focus()
	m.modalInput.SetValue("latest")
	m.modalScroll = 0
	return m
}

func visualWorkflowModel(width, height int) *model {
	m := visualSessionModel(width, height)
	m.page = pageWorkflow
	m.activeWorkflow = m.definition
	m.activeWorkflowLoaded = true
	m.activeWorkflowError = ""
	m.workflowDraft = []byte(`{"version":"draft-cjk","future_option":"保留字段"}`)
	m.workflowDraftSource = "当前工作流草稿文件名称很长 draft-with-cjk.json"
	m.workflowDraftDirty = true
	m.workflowDiagnostic = "第 2 个节点的提示词尚未校验；请检查中文内容和长路径。"
	m.status = "工作流草稿有未保存修改"
	m.activeNode = "inspect"
	m.syncViewport()
	m.partial.WriteString("模型输出：" + strings.Repeat("这是一段用于检查窄行截断与滚动的长文本。", 3))
	return m
}

func visualSettingsErrorModel(width, height int) *model {
	m := visualSessionModel(width, height)
	m.runtimeSettingsError = "模型服务暂时不可用"
	m.setPage(pageSettings)
	return m
}

func withColorProfile(t *testing.T, profile termenv.Profile) {
	t.Helper()
	previous := lipgloss.DefaultRenderer()
	previousHeading, previousMuted := headingStyle, mutedStyle
	previousActive, previousError := activeStyle, errorStyle
	renderer := lipgloss.NewRenderer(io.Discard)
	renderer.SetColorProfile(profile)
	renderer.SetHasDarkBackground(true)
	lipgloss.SetDefaultRenderer(renderer)
	headingStyle = headingStyle.Renderer(renderer)
	mutedStyle = mutedStyle.Renderer(renderer)
	activeStyle = activeStyle.Renderer(renderer)
	errorStyle = errorStyle.Renderer(renderer)
	t.Cleanup(func() {
		lipgloss.SetDefaultRenderer(previous)
		headingStyle, mutedStyle = previousHeading, previousMuted
		activeStyle, errorStyle = previousActive, previousError
	})
}

func assertFrameBounds(t *testing.T, frame string, width, height int) {
	t.Helper()
	lines := strings.Split(frame, "\n")
	if len(lines) != height {
		t.Fatalf("frame has %d rows, want %d: %s", len(lines), height, frame)
	}
	for row, line := range lines {
		if got := lipgloss.Width(line); got > width {
			t.Fatalf("row %d has width %d, want <= %d: %q", row+1, got, width, line)
		}
	}
}

func assertSnapshot(t *testing.T, name, frame string) {
	t.Helper()
	path := filepath.Join("testdata", name+".json")
	if os.Getenv("UPDATE_TUI_GOLDENS") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.MarshalIndent(strings.Split(frame, "\n"), "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(encoded, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read visual baseline %s: %v; regenerate with UPDATE_TUI_GOLDENS=1", path, err)
	}
	var want []string
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatalf("decode visual baseline %s: %v", path, err)
	}
	got := strings.Split(frame, "\n")
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("visual baseline %s differs:\n%s", path, firstFrameDifference(want, got))
	}
}

func firstFrameDifference(wantLines, gotLines []string) string {
	limit := min(len(wantLines), len(gotLines))
	for i := 0; i < limit; i++ {
		if wantLines[i] != gotLines[i] {
			return fmt.Sprintf("row %d\nwant: %q\n got: %q", i+1, wantLines[i], gotLines[i])
		}
	}
	return fmt.Sprintf("row counts differ: want %d, got %d", len(wantLines), len(gotLines))
}
