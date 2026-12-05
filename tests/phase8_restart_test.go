package tests

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Kill the CLI while a model request is outstanding, then inspect from fresh processes.
func TestPhase8ModelRequestProcessExitRequiresExplicitResume(t *testing.T) {
	var requests atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			started <- struct{}{}
			<-release
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "Node: split") {
			writeCLIModelMessage(w, `{"steps":[{"id":"inspect","title":"Inspect"}]}`)
		} else {
			writeCLIModelMessage(w, "Plan and review")
		}
	}))
	defer server.Close()
	cli := newTestCLI(t, buildJigBinary(t))
	definition := fmt.Sprintf(`{"schema_version":2,"start":"plan","model":{"model":"mock","base_url":%q,"timeout_ms":30000},"nodes":[{"id":"plan","kind":"plan","prompt":"Plan."},{"id":"split","kind":"split","prompt":"Split."},{"id":"review","kind":"agent","prompt":"Review."},{"id":"step_end","kind":"step_end"},{"id":"finish","kind":"finish"}],"edges":[{"from":"plan","to":"split","when":"next"},{"from":"split","to":"review","when":"next"},{"from":"review","to":"step_end","when":"next"},{"from":"step_end","to":"review","when":"more_steps"},{"from":"step_end","to":"finish","when":"done"}]}`, server.URL+"/v1")
	cli.config = writeTestFile(t, cli.dir, "workflow.json", []byte(definition))
	version := cli.result(t, 0, "workflow", "publish", cli.config).WorkflowVersion
	start := cli.result(t, 0, "session", "create", "--workdir", cli.dir)
	process := cli.command(t, "session", "step", "--session", start.SessionID, "--revision", "0")
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = process.Process.Kill(); _ = process.Wait() })
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("model request did not start")
	}
	if err := process.Process.Kill(); err != nil {
		close(release)
		t.Fatal(err)
	}
	_ = process.Wait()
	close(release)
	status := cli.result(t, 0, "session", "status", "--session", start.SessionID)
	assertState(t, status, "ready", 0, version)
	_ = cli.events(t, start.SessionID)
	if got := requests.Load(); got != 1 {
		t.Fatalf("inspection resent model request: %d", got)
	}
	resumed := cli.advance(t, 0, "resume", status)
	if resumed.Status != "completed" && resumed.Status != "paused" {
		t.Fatalf("explicit resume: %+v", resumed)
	}
	if got := requests.Load(); got <= 1 {
		t.Fatalf("explicit resume did not issue model requests: %d", got)
	}
}
