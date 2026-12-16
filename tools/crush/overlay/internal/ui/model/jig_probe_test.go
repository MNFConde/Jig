package model

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/x/ansi"
)

// Probe only the UI boundary. The current host exposes a node snapshot,
// not a child transcript. Never persist this projection as a tool call.
func jigProbeAgent(u *UI, s jigStatus) *chat.AgentToolMessageItem {
	input, _ := json.Marshal(map[string]string{"prompt": jigClean(s.Task)})
	call := message.ToolCall{ID: "jig-" + s.ID, Name: "agent", Input: string(input), Finished: true}
	result := message.ToolResult{ToolCallID: call.ID, Name: call.Name, Content: s.summary()}
	return chat.NewAgentToolMessageItem(u.com.Styles, call, &result, false)
}

func TestJigAgentProjection(t *testing.T) {
	u := newTestUI()
	u.chat.SetSize(100, 30)
	s := jigStatus{ID: "trial", Task: "中文任务", Status: "completed"}
	item := jigProbeAgent(u, s)
	u.chat.AppendMessages(item)
	if u.chat.MessageItem(item.ID()) != item || !item.ToggleExpanded() {
		t.Fatal("cannot expand chat item")
	}
	out := ansi.Strip(item.Render(100))
	if !strings.Contains(out, s.Task) || !strings.Contains(out, "Completed") {
		t.Fatal(out)
	}
}

type probeWorkspace struct {
	jigWorkspace
	dir string
}

func (w probeWorkspace) WorkingDir() string { return w.dir }

// Run only from host_smoke.py with its disposable interactive workspace.
func TestJigConversationProbe(t *testing.T) {
	dir := os.Getenv("JIG_PROBE_WORKSPACE")
	if dir == "" {
		t.Skip("requires isolated host")
	}
	u := newTestUI()
	u.com.Workspace = probeWorkspace{dir: dir}
	u.chat.SetSize(100, 30)
	u.EnableLocalJig()
	u.jig.init(u.com)
	const task = "检查本次工作流"
	u.textarea.SetValue(task)
	// Simulate an explicitly selected definition at the existing submit hook.
	cmd := u.jig.run(jigRequest{op: "start", arg: u.textarea.Value()})
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		v := cmd().(jigResult)
		if v.fault != "" || v.write && !v.accepted || v.status.Task != task {
			t.Fatalf("unexpected response: %s %s %q", v.fault, v.notice, v.status.Task)
		}
		if v.accepted {
			u.textarea.Reset()
		}
		u.Update(v)
		s := u.jig.status
		if s.Status == "completed" {
			item := jigProbeAgent(u, s)
			u.chat.AppendMessages(item)
			if !item.ToggleExpanded() || !strings.Contains(ansi.Strip(item.Render(100)), task) || u.chat.Len() != 1 {
				t.Fatal("missing workflow in chat")
			}
			return
		}
		time.Sleep(600 * time.Millisecond)
		cmd = u.jig.refresh(s.ID)
	}
	t.Fatal("workflow timeout")
}

func BenchmarkJigProjection(b *testing.B) {
	u := newTestUI()
	s := jigStatus{ID: "trial", Task: "中文任务", Status: "completed"}
	b.ReportAllocs()
	for b.Loop() {
		item := jigProbeAgent(u, s)
		item.ToggleExpanded()
		item.Render(100)
	}
}
