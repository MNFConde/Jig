package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jig/core"
	"jig/session"
	"jig/workflow"
)

func newWorkflowMessageModel(backend Backend) *model {
	m := &model{}
	m.ctx = context.Background()
	m.backend = backend
	m.input = textinputModelForTest()
	return m
}

func TestSubmitWorkflowCommandUsageAndBusyBranches(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	definition, err := workflow.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	manager := &workflowManagerTestBackend{testBackend: &testBackend{}, active: definition}
	tests := []struct {
		name    string
		command string
		prepare func(*model)
		want    string
	}{
		{name: "load missing path", command: "/workflow load", want: "用法：/workflow load"},
		{name: "malformed quoted path", command: "/workflow load \"unterminated", want: "解析工作流文件路径"},
		{name: "active extra argument", command: "/workflow active extra", want: "用法：/workflow refresh"},
		{name: "use unknown source", command: "/workflow use missing", want: "用法：/workflow use active|session"},
		{name: "active not loaded", command: "/workflow use active", want: "先运行 /workflow refresh"},
		{name: "session unavailable", command: "/workflow use session", want: "没有可复制的会话"},
		{name: "validate extra argument", command: "/workflow validate extra", want: "用法：/workflow validate|publish"},
		{name: "publish extra argument", command: "/workflow publish extra", want: "用法：/workflow validate|publish"},
		{name: "set missing value", command: "/workflow set model.model", want: "JSON_VALUE"},
		{name: "set unknown field", command: `/workflow set model.unrecognized "value"`, prepare: func(m *model) { m.setWorkflowDraft(raw, "test") }, want: "工作流编辑失败"},
		{name: "save missing path", command: "/workflow save", want: "JSON文件路径"},
		{name: "save without draft", command: "/workflow save draft.json", want: "没有可保存"},
		{name: "editor usage", command: "/workflow editor invalid", want: "用法：/workflow editor"},
		{name: "discard usage", command: "/workflow discard extra", want: "用法：/workflow discard"},
		{name: "discard while busy", command: "/workflow discard", prepare: func(m *model) { m.workflowBusy = true }, want: "正在进行"},
		{name: "unknown subcommand", command: "/workflow unknown", want: "用法：/workflow [refresh"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newWorkflowMessageModel(manager)
			if tc.prepare != nil {
				tc.prepare(m)
			}
			if cmd := m.submit(tc.command); cmd != nil {
				t.Fatalf("command unexpectedly started async work: %s", tc.command)
			}
			if !strings.Contains(m.status, tc.want) {
				t.Fatalf("status %q does not contain %q", m.status, tc.want)
			}
		})
	}

	m := newWorkflowMessageModel(manager)
	m.setWorkflowDraft(raw, "scratch")
	m.workflowDraftDirty = true
	if cmd := m.submit("/workflow discard"); cmd != nil {
		t.Fatal("discard unexpectedly started async work")
	}
	if len(m.workflowDraft) != 0 || m.workflowDraftDirty || !strings.Contains(m.status, "已显式丢弃") {
		t.Fatalf("discard did not clear the draft: dirty=%t bytes=%d status=%q", m.workflowDraftDirty, len(m.workflowDraft), m.status)
	}
}

func TestWorkflowDraftReadAndWriteMessagesHandleStaleAndFailure(t *testing.T) {
	m := newWorkflowMessageModel(&testBackend{})
	m.generation = 4
	m.workflowDraft = []byte("prior draft")
	m.workflowDraftDirty = true
	m.workflowBusy = true
	handled, _ := m.updateWorkflowMessage(workflowDraftMsg{generation: 3, raw: []byte("stale")})
	if !handled || !m.workflowBusy || string(m.workflowDraft) != "prior draft" {
		t.Fatalf("stale load changed current state: handled=%t busy=%t draft=%q", handled, m.workflowBusy, m.workflowDraft)
	}
	handled, _ = m.updateWorkflowMessage(workflowDraftMsg{generation: 4, source: "missing.json", err: errors.New("permission denied")})
	if !handled || !strings.Contains(m.status, "已有草稿保留") || string(m.workflowDraft) != "prior draft" || !m.workflowDraftDirty || m.workflowBusy {
		t.Fatalf("load failure lost existing draft: handled=%t status=%q draft=%q busy=%t", handled, m.status, m.workflowDraft, m.workflowBusy)
	}
	handled, _ = m.updateWorkflowMessage(workflowSaveMsg{generation: 3, path: "stale.json"})
	if !handled || m.workflowDraftSource == "stale.json" {
		t.Fatalf("stale save changed source: handled=%t source=%q", handled, m.workflowDraftSource)
	}
	m.workflowBusy = true
	handled, _ = m.updateWorkflowMessage(workflowSaveMsg{generation: 4, path: "draft.json", err: errors.New("file exists")})
	if !handled || m.workflowDraftSource == "draft.json" || !m.workflowDraftDirty || m.workflowBusy || !strings.Contains(m.status, "目标文件未覆盖") {
		t.Fatalf("failed save changed the draft: handled=%t status=%q source=%q dirty=%t", handled, m.status, m.workflowDraftSource, m.workflowDraftDirty)
	}
	m.workflowBusy = true
	handled, _ = m.updateWorkflowMessage(workflowSaveMsg{generation: 4, path: "new-draft.json"})
	if !handled || m.workflowDraftSource != "new-draft.json" || m.workflowDraftDirty || m.workflowBusy {
		t.Fatalf("successful save did not settle: handled=%t source=%q dirty=%t busy=%t", handled, m.workflowDraftSource, m.workflowDraftDirty, m.workflowBusy)
	}
}

func TestWorkflowOperationMessagesCoverValidationAndPublishOutcomes(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "examples", "quickstart.json"))
	if err != nil {
		t.Fatal(err)
	}
	definition, err := workflow.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		msg   workflowOperationMsg
		want  string
		valid string
		dirty bool
	}{
		{name: "stale generation", msg: workflowOperationMsg{generation: 1, action: "validate", expected: definition.Version}, want: "", valid: definition.Version, dirty: true},
		{name: "validation version mismatch", msg: workflowOperationMsg{generation: 2, action: "validate", expected: definition.Version, publication: core.Publication{Version: "other"}}, want: "与草稿版本", dirty: true},
		{name: "validation success", msg: workflowOperationMsg{generation: 2, action: "validate", expected: definition.Version, publication: core.Publication{Version: definition.Version}}, want: "校验通过", valid: definition.Version, dirty: true},
		{name: "publish response mismatch", msg: workflowOperationMsg{generation: 2, action: "publish", expected: definition.Version, activeRequest: 4, publication: core.Publication{Version: "published-other"}, active: workflow.Definition{Version: "active-other"}}, want: "发布已返回版本", valid: "published-other"},
		{name: "publish active read failure", msg: workflowOperationMsg{generation: 2, action: "publish", expected: definition.Version, activeRequest: 4, publication: core.Publication{Version: definition.Version}, activeReadErr: errors.New("read failed")}, want: "活跃版本刷新失败", valid: definition.Version},
		{name: "publish race", msg: workflowOperationMsg{generation: 2, action: "publish", expected: definition.Version, activeRequest: 4, publication: core.Publication{Version: definition.Version}, active: workflow.Definition{Version: "newer-version"}}, want: "可能有并发发布", valid: definition.Version},
		{name: "publish active", msg: workflowOperationMsg{generation: 2, action: "publish", expected: definition.Version, activeRequest: 4, publication: core.Publication{Version: definition.Version}, active: workflow.Definition{Version: definition.Version}}, want: "当前活跃", valid: definition.Version},
		{name: "publish error active unknown", msg: workflowOperationMsg{generation: 2, action: "publish", expected: definition.Version, activeRequest: 4, publication: core.Publication{Version: ""}, activeReadErr: errors.New("read failed"), err: errors.New("response lost")}, want: "活跃版本读取也失败", valid: definition.Version, dirty: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newWorkflowMessageModel(&testBackend{})
			m.generation = 2
			m.activeWorkflowRequest = 4
			m.workflowDraft = raw
			m.workflowDraftVersion = definition.Version
			m.workflowValidatedVersion = definition.Version
			m.workflowDraftDirty = true
			m.workflowBusy = true
			handled, _ := m.updateWorkflowMessage(tc.msg)
			if !handled {
				t.Fatal("workflow operation message was not handled")
			}
			if tc.want != "" && !strings.Contains(m.status, tc.want) {
				t.Fatalf("status %q does not contain %q", m.status, tc.want)
			}
			if m.workflowValidatedVersion != tc.valid || m.workflowDraftDirty != tc.dirty {
				t.Fatalf("message settled to validated=%q dirty=%t; want %q/%t", m.workflowValidatedVersion, m.workflowDraftDirty, tc.valid, tc.dirty)
			}
			if tc.name != "stale generation" && m.workflowBusy {
				t.Fatal("current operation remained busy")
			}
		})
	}
}

func TestEditWorkflowJSONRejectsInvalidRootsFieldsAndNodes(t *testing.T) {
	tests := []struct {
		name, raw, path, value, want string
	}{
		{name: "malformed root", raw: "{", path: "model.model", value: `"x"`, want: "合法 JSON"},
		{name: "non-object root", raw: `[]`, path: "model.model", value: `"x"`, want: "必须是合法 JSON 对象"},
		{name: "invalid literal", raw: `{}`, path: "model.model", value: `"x`, want: "JSON 字面量"},
		{name: "null literal", raw: `{}`, path: "model.model", value: `null`, want: "不能是 JSON null"},
		{name: "model wrong type", raw: `{"model":7}`, path: "model.model", value: `"x"`, want: "model 字段必须是对象"},
		{name: "timeout wrong type", raw: `{}`, path: "model.timeout_ms", value: `"30"`, want: "JSON 整数"},
		{name: "model string wrong type", raw: `{}`, path: "model.model", value: `3`, want: "JSON 字符串"},
		{name: "missing nodes", raw: `{}`, path: "nodes.inspect.prompt", value: `"x"`, want: "nodes 字段必须是数组"},
		{name: "nodes wrong type", raw: `{"nodes":{}}`, path: "nodes.inspect.prompt", value: `"x"`, want: "nodes 字段必须是数组"},
		{name: "node not object", raw: `{"nodes":[1]}`, path: "nodes.inspect.prompt", value: `"x"`, want: "必须是 JSON 对象"},
		{name: "missing node id", raw: `{"nodes":[{"id":"inspect"}]}`, path: "nodes.other.prompt", value: `"x"`, want: "没有 ID 为"},
		{name: "unsupported path", raw: `{}`, path: "unknown.field", value: `"x"`, want: "仅支持"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := editWorkflowJSON([]byte(tc.raw), tc.path, []byte(tc.value))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("editWorkflowJSON error=%v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestWorkflowRefreshAndLoadFailuresKeepCurrentDraft(t *testing.T) {
	m := newWorkflowMessageModel(&testBackend{})
	if cmd := m.refreshActiveWorkflow(); cmd != nil || !strings.Contains(m.activeWorkflowError, "不支持") {
		t.Fatalf("unsupported backend workflow read was not explicit: cmd=%t err=%q", cmd != nil, m.activeWorkflowError)
	}
	manager := &workflowManagerTestBackend{testBackend: &testBackend{}, activeErr: errors.New("offline")}
	m.backend = manager
	cmd := m.refreshActiveWorkflow()
	if cmd == nil || !m.activeWorkflowLoading {
		t.Fatal("active workflow read did not enter loading state")
	}
	updated, _ := m.Update(cmd())
	m = updated.(*model)
	if m.activeWorkflowLoading || !strings.Contains(m.status, "读取失败") || manager.activeCalls != 1 {
		t.Fatalf("active workflow failure was not reported: loading=%t status=%q calls=%d", m.activeWorkflowLoading, m.status, manager.activeCalls)
	}

	m.workflowDraft = []byte("keep this draft")
	m.workflowDraftDirty = true
	missing := filepath.Join(t.TempDir(), "missing.json")
	load := m.loadWorkflowDraft(missing)
	updated, _ = m.Update(load())
	m = updated.(*model)
	if string(m.workflowDraft) != "keep this draft" || !m.workflowDraftDirty || !strings.Contains(m.status, "载入失败") {
		t.Fatalf("missing workflow file changed the existing draft: draft=%q dirty=%t status=%q", m.workflowDraft, m.workflowDraftDirty, m.status)
	}
}

func TestWorkflowDraftLoaderRejectsOversizedFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.json")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(make([]byte, maxWorkflowDraftBytes+1)); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	m := newWorkflowMessageModel(&testBackend{})
	cmd := m.loadWorkflowDraft(path)
	updated, _ := m.Update(cmd())
	m = updated.(*model)
	if !strings.Contains(m.status, "workflow file exceeds") || len(m.workflowDraft) != 0 {
		t.Fatalf("oversized draft was accepted: bytes=%d status=%q", len(m.workflowDraft), m.status)
	}
}

func TestWorkflowDraftClearOnSessionSwitchPreservesOldSessionContract(t *testing.T) {
	m := newWorkflowMessageModel(&testBackend{})
	m.generation = 1
	m.state = session.Session{ID: "old-session"}
	m.input.SetValue("old session draft")
	m.input.SetCursor(4)
	updated, _ := m.Update(loadedMsg{generation: 1, state: session.Session{ID: "new-session", Status: "ready"}})
	m = updated.(*model)
	if m.state.ID != "new-session" || m.input.Value() != "" {
		t.Fatalf("session switch reused previous input: id=%q input=%q", m.state.ID, m.input.Value())
	}
	m.input.SetValue("new session draft")
	m.input.SetCursor(3)
	updated, _ = m.Update(loadedMsg{generation: 1, state: session.Session{ID: "old-session", Status: "ready"}})
	m = updated.(*model)
	if m.state.ID != "old-session" || m.input.Value() != "old session draft" || m.input.Position() != 4 {
		t.Fatalf("old session draft was not restored: id=%q input=%q cursor=%d", m.state.ID, m.input.Value(), m.input.Position())
	}
}
