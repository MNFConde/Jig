package tests

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCLI(t *testing.T) {
	binary := buildJigBinary(t)

	t.Run("integration errors remain machine readable", func(t *testing.T) {
		cli := newTestCLI(t, binary)
		assertError(t, cli.result(t, 2, "session", "unknown"), "invalid_request")
		assertError(t, cli.result(t, 2, "workflow", "unknown"), "invalid_request")
		assertError(t, cli.result(t, 2, "session", "status", "--session", strings.Repeat("0", 32)), "not_found")
	})

	t.Run("compress, resolve sources, and resume in separate processes", func(t *testing.T) {
		cli := newTestCLI(t, binary)
		published := cli.result(t, 0, "workflow", "publish", cli.config)
		start := cli.result(t, 0, "session", "create", "--workdir", cli.dir)
		first := cli.result(t, 0, "session", "add", "--session", start.SessionID, "--revision", "0", "--text", "repeat")
		second := cli.result(t, 0, "session", "add", "--session", first.SessionID, "--revision", "1", "--text", "repeat")
		paused := cli.advance(t, 0, "step", second)
		assertState(t, paused, "paused", 3, published.WorkflowVersion)
		appended := cli.result(t, 0, "session", "add", "--session", paused.SessionID, "--revision", "3", "--text", "added while paused")
		assertState(t, appended, "paused", 4, published.WorkflowVersion)
		compressed := cli.result(t, 0, "session", "compress", "--session", paused.SessionID, "--revision", "4", "--text", "Caller summary")
		assertState(t, compressed, "paused", 5, published.WorkflowVersion)
		if compressed.SummaryID == "" {
			t.Fatal("compression returned no summary ID")
		}
		resolved := cli.result(t, 0, "session", "sources", "--session", paused.SessionID, "--summary", compressed.SummaryID)
		if resolved.Sources == nil || len(*resolved.Sources) != 3 || (*resolved.Sources)[0].Text != "repeat" || (*resolved.Sources)[1].Text != "repeat" || (*resolved.Sources)[2].Text != "added while paused" {
			t.Fatalf("resolved sources=%+v", resolved.Sources)
		}
		added := cli.result(t, 0, "session", "add", "--session", compressed.SessionID, "--revision", "5", "--text", "after summary")
		completed := cli.advance(t, 0, "resume", added)
		assertState(t, completed, "completed", 7, published.WorkflowVersion)
		cli.assertRuns(t, 2)
		log, err := os.ReadFile(filepath.Join(cli.dir, "checks.log"))
		if err != nil || string(log) != "verified\nverified\n" {
			t.Fatalf("action log=%q err=%v", log, err)
		}
	})

	t.Run("two processes and pinned workflow", func(t *testing.T) {
		cli := newTestCLI(t, binary)
		config := cli.config
		valid := cli.result(t, 0, "workflow", "validate", config)
		if _, err := os.Stat(cli.db); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("validation opened database: %v", err)
		}
		published := cli.result(t, 0, "workflow", "publish", config)
		if valid.WorkflowVersion != published.WorkflowVersion {
			t.Fatal("validation and publication versions differ")
		}
		start := cli.result(t, 0, "session", "create", "--workdir", cli.dir)
		assertState(t, start, "ready", 0, published.WorkflowVersion)
		add := cli.result(t, 0, "session", "add", "--session", start.SessionID, "--revision", "0", "--text", "Run both steps.")
		assertState(t, add, "ready", 1, published.WorkflowVersion)
		if add.CheckpointID != start.CheckpointID {
			t.Fatal("appending a message changed the checkpoint")
		}
		first := cli.advance(t, 0, "step", add)
		assertState(t, first, "paused", 2, published.WorkflowVersion)
		if first.CheckpointID == start.CheckpointID {
			t.Fatal("first step did not commit a checkpoint")
		}
		paused := cli.result(t, 0, "session", "status", "--session", first.SessionID)
		assertState(t, paused, "paused", 2, published.WorkflowVersion)
		if paused.CheckpointID != first.CheckpointID {
			t.Fatal("persisted pause has the wrong checkpoint")
		}
		cli.assertRuns(t, 1)
		before := cli.events(t, first.SessionID)
		assertNodeOrder(t, before, 1, "explore", "execute", "test", "review", "record", "progress", "step_end")

		// Publish a different review prompt, then try publishing an invalid edge.
		original := readTestFile(t, config)
		later := bytes.ReplaceAll(original, []byte("Review the change and test result."), []byte("Review the next workflow."))
		next := cli.result(t, 0, "workflow", "publish", writeTestFile(t, cli.dir, "next.json", later))
		if next.WorkflowVersion == published.WorkflowVersion {
			t.Fatal("changed prompt yielded the original version")
		}
		wrong := bytes.ReplaceAll(later, []byte("\"to\": \"explore\""), []byte("\"to\": \"missing\""))
		rejected := cli.result(t, 2, "workflow", "publish", writeTestFile(t, cli.dir, "invalid.json", wrong))
		assertError(t, rejected, "invalid_request")
		newSession := cli.result(t, 0, "session", "create", "--workdir", t.TempDir())
		assertState(t, newSession, "ready", 0, next.WorkflowVersion)
		assertError(t, cli.advance(t, 3, "step", add), "conflict")
		cli.assertRuns(t, 1)

		second := cli.advance(t, 0, "resume", first)
		assertState(t, second, "completed", 3, published.WorkflowVersion)
		if second.CheckpointID == first.CheckpointID {
			t.Fatal("second step did not commit a checkpoint")
		}
		cli.assertRuns(t, 2)
		all := cli.events(t, first.SessionID)
		assertNodeOrder(t, all, 2, "explore", "execute", "test", "review", "record", "progress", "step_end")
		oldPrompts, commands, plans, splits := 0, 0, 0, 0
		for i, event := range all {
			if event.Seq != int64(i)+1 || event.SessionID != first.SessionID || event.WorkflowVersion != published.WorkflowVersion {
				t.Fatalf("inconsistent event: %+v", event)
			}
			if event.NodeID == "review" && bytes.Contains(event.Data, []byte("Review the change and test result.")) {
				oldPrompts++
			}
			switch event.Type {
			case "plan":
				plans++
			case "split":
				splits++
			case "command":
				commands++
				var payload struct {
					Result        struct{ Stdout string }
					AgentResponse string `json:"agent_response"`
				}
				if err := json.Unmarshal(event.Data, &payload); err != nil || strings.TrimSpace(payload.Result.Stdout) != strconv.Itoa(event.Step) || payload.AgentResponse == "" {
					t.Fatalf("command output missing for step %d: %s", event.Step, event.Data)
				}
			}
		}
		if oldPrompts != 2 || commands != 2 || plans != 1 || splits != 1 || all[len(all)-1].Type != "completed" {
			t.Fatalf("old prompts=%d, commands=%d, plans=%d, splits=%d", oldPrompts, commands, plans, splits)
		}
		last := before[len(before)-1].Seq
		got := cli.invoke(t, 0, "session", "events", "--format", "jsonl", "--session", second.SessionID, "--after", strconv.FormatInt(last, 10))
		assertEventStream(t, got, last, all[len(all)-1].Seq, second)
	})
	t.Run("failed and uncertain commands", func(t *testing.T) {
		cli := newTestCLI(t, binary)
		cli.replaceCommand(t, "printf broken >&2; exit 17")
		version := cli.result(t, 0, "workflow", "publish", cli.config).WorkflowVersion
		start := cli.result(t, 0, "session", "create", "--workdir", cli.dir)
		failed := cli.advance(t, 1, "step", start)
		assertState(t, failed, "failed", 1, version)
		assertError(t, failed, "execution_error")
		if failed.CheckpointID != start.CheckpointID {
			t.Fatal("failed action advanced the checkpoint")
		}
		assertError(t, cli.advance(t, 2, "resume", failed), "invalid_request")
		assertError(t, cli.result(t, 2, "session", "retry", "--session", failed.SessionID, "--revision", "1"), "invalid_request")
		events := cli.events(t, start.SessionID)
		assertNodeOrder(t, events, 1, "explore", "execute", "test")
		if !slices.ContainsFunc(events, func(e cliEvent) bool {
			return e.Type == "command" && bytes.Contains(e.Data, []byte("\"exit_code\":17")) && bytes.Contains(e.Data, []byte("\"stderr\":\"broken\""))
		}) {
			t.Fatal("failed command outcome missing")
		}

		cli = newTestCLI(t, binary)
		cli.replaceCommand(t, "printf 'verified\\n' >> checks.log; touch ready; for i in $(seq 1 250); do [ -e release ] && break; sleep .02; done; touch finished")
		version = cli.result(t, 0, "workflow", "publish", cli.config).WorkflowVersion
		start = cli.result(t, 0, "session", "create", "--workdir", cli.dir)
		first := cli.command(t, "session", "step", "--session", start.SessionID, "--revision", "0")
		if err := first.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = os.WriteFile(filepath.Join(cli.dir, "release"), nil, 0o600)
			if first.ProcessState == nil {
				_ = first.Process.Kill()
				_ = first.Wait()
			}
		})
		waitForTestFile(t, filepath.Join(cli.dir, "ready"))
		assertError(t, cli.advance(t, 3, "step", start), "conflict")
		cli.assertRuns(t, 1)
		if err := first.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		if err := first.Wait(); err == nil {
			t.Fatal("step process did not terminate by signal")
		}
		writeTestFile(t, cli.dir, "release", nil)
		waitForTestFile(t, filepath.Join(cli.dir, "finished"))
		pending := cli.advance(t, 4, "resume", start)
		assertState(t, pending, "pending_confirmation", 1, version)
		failure := cli.result(t, 0, "session", "failure", "--session", start.SessionID)
		if failure.Failure == nil || len(failure.Failure.Events) != 1 || failure.Failure.Events[0].NodeID != "test" || failure.Failure.Events[0].Step != 1 || len(failure.Failure.Actions) != 1 || failure.Failure.Actions[0].Key != "1:test" || !slices.Contains(failure.Failure.Recovery, "confirm") || !slices.Contains(failure.Failure.Recovery, "retry") {
			t.Fatalf("failure query lost action fencing details: %+v", failure.Failure)
		}
		assertError(t, pending, "pending_confirmation")
		if pending.CheckpointID != start.CheckpointID {
			t.Fatal("unknown action outcome advanced the checkpoint")
		}
		assertState(t, cli.advance(t, 4, "resume", pending), "pending_confirmation", 1, version)
		cli.assertRuns(t, 1)
	})
	t.Run("historical checkpoints can be rewound and forked", func(t *testing.T) {
		cli := newTestCLI(t, binary)
		version := cli.result(t, 0, "workflow", "publish", cli.config).WorkflowVersion
		start := cli.result(t, 0, "session", "create", "--workdir", cli.dir)
		base := start.CheckpointID
		_ = cli.result(t, 0, "session", "add", "--session", start.SessionID, "--revision", "0", "--text", "first")
		_ = cli.result(t, 0, "session", "add", "--session", start.SessionID, "--revision", "1", "--text", "second")
		checkpoints := cli.result(t, 0, "session", "checkpoints", "--session", start.SessionID)
		if checkpoints.Checkpoints == nil || len(*checkpoints.Checkpoints) != 1 {
			t.Fatalf("checkpoints=%+v", checkpoints.Checkpoints)
		}
		rewound := cli.result(t, 0, "session", "rewind", "--session", start.SessionID, "--revision", "2", "--checkpoint", base)
		if rewound.Status != "ready" || rewound.Revision == nil || *rewound.Revision != 3 {
			t.Fatalf("rewind=%+v", rewound)
		}
		if len(cli.events(t, start.SessionID)) < 4 {
			t.Fatal("rewind removed original events")
		}
		fork := cli.result(t, 0, "session", "fork", "--session", start.SessionID, "--revision", "3", "--checkpoint", base, "--workdir", t.TempDir())
		if fork.SessionID == start.SessionID || fork.WorkflowVersion != version || fork.Revision == nil || *fork.Revision != 0 {
			t.Fatalf("fork=%+v", fork)
		}
	})

}

func TestCLIConfirmAndRetryRecovery(t *testing.T) {
	binary := buildJigBinary(t)
	for _, mode := range []string{"confirm", "retry"} {
		t.Run(mode, func(t *testing.T) {
			cli := newTestCLI(t, binary)
			cli.replaceCommand(t, "printf 'x\\n' >> checks.log; touch started; while [ ! -e release ]; do sleep .02; done")
			version := cli.result(t, 0, "workflow", "publish", cli.config).WorkflowVersion
			start := cli.result(t, 0, "session", "create", "--workdir", cli.dir)
			process := cli.command(t, "session", "step", "--session", start.SessionID, "--revision", "0")
			if err := process.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = os.WriteFile(filepath.Join(cli.dir, "release"), nil, 0600)
				if process.ProcessState == nil {
					_ = process.Process.Kill()
					_ = process.Wait()
				}
			})
			waitForTestFile(t, filepath.Join(cli.dir, "started"))
			_ = process.Process.Kill()
			_ = process.Wait()
			writeTestFile(t, cli.dir, "release", nil)
			pending := cli.advance(t, 4, "resume", start)
			assertState(t, pending, "pending_confirmation", 1, version)
			var recovered response
			if mode == "confirm" {
				path := writeTestFile(t, cli.dir, "result.json", []byte(`{"exit_code":0,"stdout":"verified","stderr":"","stdout_truncated":false,"stderr_truncated":false}`))
				recovered = cli.result(t, 0, "session", "confirm", "--session", start.SessionID, "--revision", "1", "--action", "1:test", "--result", path)
			} else {
				recovered = cli.result(t, 0, "session", "retry", "--session", start.SessionID, "--revision", "1", "--action", "1:test")
			}
			assertState(t, recovered, "ready", 2, version)
			assertError(t, cli.result(t, 3, "session", "retry", "--session", start.SessionID, "--revision", "1", "--action", "1:test"), "conflict")
			advanced := cli.advance(t, 0, "resume", recovered)
			assertState(t, advanced, "paused", 3, version)
			wantRuns := "x\n"
			if mode == "retry" {
				wantRuns += "x\n"
			}
			if got := string(readTestFile(t, filepath.Join(cli.dir, "checks.log"))); got != wantRuns {
				t.Fatalf("actions ran unexpectedly, checks.log=%q", got)
			}
		})
	}
}

func TestCLIReusesActionResultAfterKillBeforeCheckpoint(t *testing.T) {
	binary := buildJigBinary(t)
	cli := newTestCLI(t, binary)
	var commandRequests atomic.Int32
	blocked := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		text := string(body)
		switch {
		case strings.Contains(text, "Node: plan"):
			writeCLIModelMessage(w, "Plan ready.")
		case strings.Contains(text, "Node: split"):
			writeCLIModelMessage(w, `{"steps":[{"id":"one","title":"One"}]}`)
		case strings.Contains(text, "Node: check"):
			if commandRequests.Add(1) == 1 {
				select {
				case blocked <- struct{}{}:
				default:
				}
				<-r.Context().Done()
				return
			}
			writeCLIModelMessage(w, "Checked.")
		default:
			t.Errorf("unexpected model request: %s", text)
			writeCLIModelMessage(w, "unexpected")
		}
	}))
	defer server.Close()
	cli.config = writeTestFile(t, cli.dir, "workflow.json", []byte(fmt.Sprintf(`{"schema_version":2,"start":"plan","model":{"model":"mock","base_url":%q,"timeout_ms":10000},"nodes":[{"id":"plan","kind":"plan","prompt":"Plan."},{"id":"split","kind":"split","prompt":"Split."},{"id":"check","kind":"command","prompt":"Review result.","argv":["sh","-c","printf 'ran\\n' >> action-count"],"on_failure":"stop","timeout_ms":5000},{"id":"step_end","kind":"step_end"},{"id":"finish","kind":"finish"}],"edges":[{"from":"plan","to":"split","when":"next"},{"from":"split","to":"check","when":"next"},{"from":"check","to":"step_end","when":"next"},{"from":"step_end","to":"check","when":"more_steps"},{"from":"step_end","to":"finish","when":"done"}]}`, server.URL+"/v1")))
	version := cli.result(t, 0, "workflow", "publish", cli.config).WorkflowVersion
	start := cli.result(t, 0, "session", "create", "--workdir", cli.dir)
	assertState(t, start, "ready", 0, version)
	process := cli.command(t, "session", "step", "--session", start.SessionID, "--revision", "0")
	process.Stdout = io.Discard
	process.Stderr = io.Discard
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if process.ProcessState == nil {
			_ = process.Process.Kill()
			_ = process.Wait()
		}
	})
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("command model callback was not reached")
	}
	if got := string(readTestFile(t, filepath.Join(cli.dir, "action-count"))); got != "ran\n" {
		t.Fatalf("command did not run exactly once before model callback: %q", got)
	}
	if err := process.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = process.Wait()
	if got := cli.advance(t, 0, "resume", start); got.Status != "completed" || *got.Revision != 1 {
		t.Fatalf("new-process resume after post-result kill = %+v", got)
	}
	if got := string(readTestFile(t, filepath.Join(cli.dir, "action-count"))); got != "ran\n" {
		t.Fatalf("durable command result was not reused: %q", got)
	}
	if commandRequests.Load() != 2 {
		t.Fatalf("command review requests=%d; expected interrupted request plus resumed request", commandRequests.Load())
	}
}
