package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type phase4HTTPResult struct {
	SessionID       string `json:"session_id"`
	Revision        int64  `json:"revision"`
	CheckpointID    string `json:"checkpoint_id"`
	WorkflowVersion string `json:"workflow_version"`
	Status          string `json:"status"`
}

type phase4HTTPError struct {
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
	Session *phase4HTTPResult `json:"session"`
}

type phase4Event struct {
	Seq             int64  `json:"seq"`
	SessionID       string `json:"session_id"`
	WorkflowVersion string `json:"workflow_version"`
	Type            string `json:"type"`
}

type phase4EventBatch struct {
	Session    phase4HTTPResult `json:"session"`
	Events     []phase4Event    `json:"events"`
	NextCursor int64            `json:"next_cursor"`
}

type phase4Server struct {
	binary  string
	db      string
	base    string
	cliDir  string
	address string
	command *exec.Cmd
	output  bytes.Buffer
}

func newPhase4Server(t *testing.T) *phase4Server {
	t.Helper()
	dir := t.TempDir()
	binary := filepath.Join(dir, "jig")
	if output, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build Jig: %v\n%s", err, output)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "phase4.db")
	server := &phase4Server{binary: binary, db: db, address: address, base: "http://" + address, cliDir: filepath.Join(dir, "cli-work")}
	server.start(t)
	t.Cleanup(func() { server.stop(t) })
	return server
}

func (s *phase4Server) start(t *testing.T) {
	t.Helper()
	s.output.Reset()
	s.command = exec.Command(s.binary, "--db", s.db, "serve", "--listen", s.address)
	s.command.Stdout = &s.output
	s.command.Stderr = &s.output
	if err := s.command.Start(); err != nil {
		t.Fatalf("start Jig serve: %v", err)
	}
	base := s.base
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		response, requestErr := client.Get(base + "/healthz")
		if requestErr == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return
			}
		}
		if s.command.ProcessState != nil {
			t.Fatalf("Jig serve exited early: %s", s.output.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("Jig serve did not become ready: %s", s.output.String())
}

func (s *phase4Server) stop(t *testing.T) {
	t.Helper()
	if s.command == nil || s.command.Process == nil || s.command.ProcessState != nil {
		return
	}
	_ = s.command.Process.Signal(os.Interrupt)
	finished := make(chan error, 1)
	go func() { finished <- s.command.Wait() }()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		_ = s.command.Process.Kill()
		<-finished
	}
}

func (s *phase4Server) cli(t *testing.T, expected int, args ...string) response {
	t.Helper()
	full := append([]string{"--db", s.db}, args...)
	command := exec.CommandContext(t.Context(), s.binary, full...)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	code := 0
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		} else {
			t.Fatalf("run CLI %v: %v", args, err)
		}
	}
	if code != expected {
		t.Fatalf("CLI %v exit=%d want=%d stdout=%s stderr=%s", args, code, expected, stdout.String(), stderr.String())
	}
	var result response
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode CLI %v: %v; stdout=%s", args, err, stdout.String())
	}
	return result
}

func (s *phase4Server) request(t *testing.T, method, path string, body any, output any) (*http.Response, phase4HTTPError) {
	t.Helper()
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(t.Context(), method, s.base+path, payload)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("HTTP %s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	if output != nil && response.StatusCode < 400 {
		if err := json.NewDecoder(response.Body).Decode(output); err != nil {
			t.Fatalf("decode HTTP %s %s: %v", method, path, err)
		}
	}
	var apiErr phase4HTTPError
	if response.StatusCode >= 400 {
		if err := json.NewDecoder(response.Body).Decode(&apiErr); err != nil {
			t.Fatalf("decode HTTP error %s %s: %v", method, path, err)
		}
	}
	return response, apiErr
}

func phase4Workflow(command string) []byte {
	return []byte(fmt.Sprintf(`{"schema_version":1,"start":"plan","steps":["One","Two"],"nodes":[{"id":"plan","kind":"plan","prompt":"Plan."},{"id":"split","kind":"split","prompt":"Split."},{"id":"action","kind":"command","prompt":"Check action.","argv":["sh","-c",%q],"on_failure":"stop","timeout_ms":5000},{"id":"step_end","kind":"step_end"},{"id":"finish","kind":"finish"}],"edges":[{"from":"plan","to":"split","when":"next"},{"from":"split","to":"action","when":"next"},{"from":"action","to":"step_end","when":"next"},{"from":"step_end","to":"action","when":"more_steps"},{"from":"step_end","to":"finish","when":"done"}]}`, command))
}

func TestPhase4CLIHTTPRevisionRaceAndSSEResume(t *testing.T) {
	server := newPhase4Server(t)
	workDir := t.TempDir()
	definition := phase4Workflow("printf 'once\\n' >> runs.log; sleep 0.15")
	var publication struct {
		WorkflowVersion string `json:"workflow_version"`
		Status          string `json:"status"`
	}
	httpResp, _ := server.request(t, http.MethodPost, "/api/v1/workflows/publish", json.RawMessage(definition), &publication)
	if httpResp.StatusCode != http.StatusOK || publication.WorkflowVersion == "" || publication.Status != "published" {
		t.Fatalf("publish response=%d publication=%+v", httpResp.StatusCode, publication)
	}
	var created phase4HTTPResult
	httpResp, _ = server.request(t, http.MethodPost, "/api/v1/sessions", map[string]string{"workdir": workDir}, &created)
	if httpResp.StatusCode != http.StatusCreated || created.Status != "ready" || created.WorkflowVersion != publication.WorkflowVersion {
		t.Fatalf("create response=%d session=%+v", httpResp.StatusCode, created)
	}

	cliResult := make(chan response, 1)
	cliErr := make(chan error, 1)
	go func() {
		command := exec.CommandContext(t.Context(), server.binary, "--db", server.db, "session", "step", "--session", created.SessionID, "--revision", "0")
		var stdout, stderr bytes.Buffer
		command.Stdout, command.Stderr = &stdout, &stderr
		err := command.Run()
		if err != nil {
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 3 {
				cliErr <- fmt.Errorf("CLI exit %v stdout=%s stderr=%s", err, stdout.String(), stderr.String())
				return
			} else {
				cliErr <- nil
				return
			}
		}
		var result response
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			cliErr <- err
			return
		}
		cliResult <- result
		cliErr <- nil
	}()
	var httpResult phase4HTTPResult
	httpResponse, httpError := server.request(t, http.MethodPost, "/api/v1/sessions/"+created.SessionID+"/step", map[string]int{"revision": 0}, &httpResult)
	if httpResponse.StatusCode != http.StatusOK && !(httpResponse.StatusCode == http.StatusConflict && httpError.Error.Code == "conflict") {
		t.Fatalf("HTTP step response=%d error=%+v body session=%+v", httpResponse.StatusCode, httpError, httpError.Session)
	}
	if err := <-cliErr; err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-cliResult:
		if httpResponse.StatusCode == http.StatusOK && result.Revision == nil || *result.Revision != 1 {
			t.Fatalf("CLI result=%+v", result)
		}
	case <-time.After(time.Second):
		if httpResponse.StatusCode != http.StatusOK {
			t.Fatal("neither interface reported a successful revision")
		}
	}
	status := created
	response, _ := server.request(t, http.MethodGet, "/api/v1/sessions/"+created.SessionID, nil, &status)
	if response.StatusCode != http.StatusOK || status.Revision != 1 || status.Status != "paused" {
		t.Fatalf("state after race: response=%d state=%+v", response.StatusCode, status)
	}
	runs, err := os.ReadFile(filepath.Join(workDir, "runs.log"))
	if err != nil || string(runs) != "once\n" {
		t.Fatalf("side effect count log=%q err=%v", runs, err)
	}

	var batch phase4EventBatch
	response, _ = server.request(t, http.MethodGet, "/api/v1/sessions/"+created.SessionID+"/events", nil, &batch)
	if response.StatusCode != http.StatusOK || batch.NextCursor == 0 || batch.Session.Revision != 1 {
		t.Fatalf("event snapshot response=%d batch=%+v", response.StatusCode, batch)
	}
	initialCursor := batch.NextCursor
	streamCtx, cancel := context.WithCancel(t.Context())
	streamReq, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, server.base+"/api/v1/sessions/"+created.SessionID+"/events/stream?after="+strconv.FormatInt(initialCursor, 10), nil)
	streamResponse, err := http.DefaultClient.Do(streamReq)
	if err != nil {
		t.Fatal(err)
	}
	if streamResponse.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("SSE Content-Type=%q", streamResponse.Header.Get("Content-Type"))
	}
	stepDone := make(chan struct{})
	go func() {
		defer close(stepDone)
		_, _ = server.request(t, http.MethodPost, "/api/v1/sessions/"+created.SessionID+"/step", map[string]int{"revision": 1}, &phase4HTTPResult{})
	}()
	firstSSEID := newPhase4SSEReader(streamResponse.Body).next(t)
	cancel()
	_ = streamResponse.Body.Close()
	<-stepDone
	if firstSSEID <= initialCursor {
		t.Fatalf("SSE id %d did not advance beyond initial cursor %d", firstSSEID, initialCursor)
	}

	var remaining phase4EventBatch
	response, _ = server.request(t, http.MethodGet, "/api/v1/sessions/"+created.SessionID+"/events?after="+strconv.FormatInt(firstSSEID, 10), nil, &remaining)
	if response.StatusCode != http.StatusOK || len(remaining.Events) == 0 {
		t.Fatalf("expected persisted events after disconnect: response=%d batch=%+v", response.StatusCode, remaining)
	}
	resumeCtx, resumeCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer resumeCancel()
	resumeReq, _ := http.NewRequestWithContext(resumeCtx, http.MethodGet, server.base+"/api/v1/sessions/"+created.SessionID+"/events/stream?after="+strconv.FormatInt(firstSSEID, 10), nil)
	resumeResponse, err := http.DefaultClient.Do(resumeReq)
	if err != nil {
		t.Fatal(err)
	}
	defer resumeResponse.Body.Close()
	if resumeResponse.StatusCode != http.StatusOK || resumeResponse.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("reconnect response=%d type=%q", resumeResponse.StatusCode, resumeResponse.Header.Get("Content-Type"))
	}
	got := make([]int64, 0, len(remaining.Events))
	streamReader := newPhase4SSEReader(resumeResponse.Body)
	for range remaining.Events {
		got = append(got, streamReader.next(t))
	}
	for i, event := range remaining.Events {
		if got[i] != event.Seq || got[i] <= firstSSEID {
			t.Fatalf("resumed SSE IDs=%v, persisted events=%+v", got, remaining.Events)
		}
	}
}

type phase4SSEReader struct{ scanner *bufio.Scanner }

func newPhase4SSEReader(body io.Reader) *phase4SSEReader {
	return &phase4SSEReader{scanner: bufio.NewScanner(body)}
}

func (r *phase4SSEReader) next(t *testing.T) int64 {
	t.Helper()
	for r.scanner.Scan() {
		line := r.scanner.Text()
		if strings.HasPrefix(line, "id: ") {
			id, err := strconv.ParseInt(strings.TrimPrefix(line, "id: "), 10, 64)
			if err != nil {
				t.Fatalf("invalid SSE id %q: %v", line, err)
			}
			return id
		}
	}
	t.Fatalf("SSE stream ended before an event: %v", r.scanner.Err())
	return 0
}

func TestPhase4HotPublishBindsOldAndNewSessions(t *testing.T) {
	server := newPhase4Server(t)
	workDir := t.TempDir()
	firstDefinition := phase4Workflow("printf 'versioned\\n' >> runs.log")
	secondDefinition := bytes.Replace(firstDefinition, []byte("Check action."), []byte("Check action after update."), 1)
	var firstPublication struct {
		WorkflowVersion string `json:"workflow_version"`
	}
	response, _ := server.request(t, http.MethodPost, "/api/v1/workflows/publish", json.RawMessage(firstDefinition), &firstPublication)
	if response.StatusCode != http.StatusOK || firstPublication.WorkflowVersion == "" {
		t.Fatalf("first publish status=%d version=%q", response.StatusCode, firstPublication.WorkflowVersion)
	}
	var oldSession phase4HTTPResult
	response, _ = server.request(t, http.MethodPost, "/api/v1/sessions", map[string]string{"workdir": workDir}, &oldSession)
	if response.StatusCode != http.StatusCreated || oldSession.WorkflowVersion != firstPublication.WorkflowVersion {
		t.Fatalf("old session status=%d value=%+v", response.StatusCode, oldSession)
	}
	var secondPublication struct {
		WorkflowVersion string `json:"workflow_version"`
	}
	response, _ = server.request(t, http.MethodPost, "/api/v1/workflows/publish", json.RawMessage(secondDefinition), &secondPublication)
	if response.StatusCode != http.StatusOK || secondPublication.WorkflowVersion == firstPublication.WorkflowVersion {
		t.Fatalf("second publish status=%d publication=%+v", response.StatusCode, secondPublication)
	}
	invalid := bytes.Replace(secondDefinition, []byte(`"to":"finish"`), []byte(`"to":"missing"`), 1)
	response, apiError := server.request(t, http.MethodPost, "/api/v1/workflows/publish", json.RawMessage(invalid), nil)
	if response.StatusCode != http.StatusBadRequest || apiError.Error.Code != "invalid_request" {
		t.Fatalf("invalid publish response=%d error=%+v", response.StatusCode, apiError)
	}
	var newSession phase4HTTPResult
	response, _ = server.request(t, http.MethodPost, "/api/v1/sessions", map[string]string{"workdir": t.TempDir()}, &newSession)
	if response.StatusCode != http.StatusCreated || newSession.WorkflowVersion != secondPublication.WorkflowVersion {
		t.Fatalf("new session response=%d session=%+v", response.StatusCode, newSession)
	}
	cliOld := server.cli(t, 0, "session", "step", "--session", oldSession.SessionID, "--revision", "0")
	if cliOld.WorkflowVersion != firstPublication.WorkflowVersion || cliOld.Status != "paused" {
		t.Fatalf("old session lost its pinned version: %+v", cliOld)
	}
	oldEvents := server.cli(t, 0, "session", "events", "--session", oldSession.SessionID)
	if oldEvents.Events == nil || len(*oldEvents.Events) == 0 {
		t.Fatalf("old session events missing: %+v", oldEvents)
	}
	for _, event := range *oldEvents.Events {
		if event.WorkflowVersion != firstPublication.WorkflowVersion {
			t.Fatalf("old session event bound to wrong version: %+v", event)
		}
	}
	var persistedActive phase4HTTPResult
	response, _ = server.request(t, http.MethodGet, "/api/v1/sessions/"+newSession.SessionID, nil, &persistedActive)
	if response.StatusCode != http.StatusOK || persistedActive.WorkflowVersion != secondPublication.WorkflowVersion {
		t.Fatalf("active session state changed after rejected publish: response=%d state=%+v", response.StatusCode, persistedActive)
	}
}

func TestPhase4ServiceRestartRestoresActiveWorkflowAndSessionVersion(t *testing.T) {
	server := newPhase4Server(t)
	workDir := t.TempDir()
	definition := phase4Workflow("printf 'resumed\\n' >> runs.log")
	var publication struct {
		WorkflowVersion string `json:"workflow_version"`
	}
	response, _ := server.request(t, http.MethodPost, "/api/v1/workflows/publish", json.RawMessage(definition), &publication)
	if response.StatusCode != http.StatusOK || publication.WorkflowVersion == "" {
		t.Fatalf("publish status=%d version=%q", response.StatusCode, publication.WorkflowVersion)
	}
	var created phase4HTTPResult
	response, _ = server.request(t, http.MethodPost, "/api/v1/sessions", map[string]string{"workdir": workDir}, &created)
	if response.StatusCode != http.StatusCreated || created.WorkflowVersion != publication.WorkflowVersion {
		t.Fatalf("create status=%d session=%+v", response.StatusCode, created)
	}
	_ = server.cli(t, 0, "session", "add", "--session", created.SessionID, "--revision", "0", "--text", "resume after service restart")

	server.stop(t)
	server.start(t)
	var restored phase4HTTPResult
	response, _ = server.request(t, http.MethodGet, "/api/v1/sessions/"+created.SessionID, nil, &restored)
	if response.StatusCode != http.StatusOK || restored.SessionID != created.SessionID || restored.Revision != 1 || restored.Status != "ready" || restored.WorkflowVersion != publication.WorkflowVersion {
		t.Fatalf("restored status=%d session=%+v, want session=%s revision=1 ready version=%s", response.StatusCode, restored, created.SessionID, publication.WorkflowVersion)
	}
	var resumed phase4HTTPResult
	response, _ = server.request(t, http.MethodPost, "/api/v1/sessions/"+created.SessionID+"/step", map[string]int{"revision": 1}, &resumed)
	if response.StatusCode != http.StatusOK || resumed.Status != "paused" || resumed.Revision != 2 || resumed.WorkflowVersion != publication.WorkflowVersion {
		t.Fatalf("resumed status=%d session=%+v", response.StatusCode, resumed)
	}
	if output, err := os.ReadFile(filepath.Join(workDir, "runs.log")); err != nil || string(output) != "resumed\n" {
		t.Fatalf("resumed action output=%q err=%v; expected exactly one execution", output, err)
	}
	var newSession phase4HTTPResult
	response, _ = server.request(t, http.MethodPost, "/api/v1/sessions", map[string]string{"workdir": t.TempDir()}, &newSession)
	if response.StatusCode != http.StatusCreated || newSession.WorkflowVersion != publication.WorkflowVersion {
		t.Fatalf("active workflow after restart status=%d session=%+v want version=%s", response.StatusCode, newSession, publication.WorkflowVersion)
	}
}

func TestPhase4SSELastEventIDOverridesAfter(t *testing.T) {
	server := newPhase4Server(t)
	definition := phase4Workflow("true")
	var publication struct {
		WorkflowVersion string `json:"workflow_version"`
	}
	response, _ := server.request(t, http.MethodPost, "/api/v1/workflows/publish", json.RawMessage(definition), &publication)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("publish status=%d", response.StatusCode)
	}
	var created phase4HTTPResult
	response, _ = server.request(t, http.MethodPost, "/api/v1/sessions", map[string]string{"workdir": t.TempDir()}, &created)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create status=%d", response.StatusCode)
	}
	_ = server.cli(t, 0, "session", "add", "--session", created.SessionID, "--revision", "0", "--text", "hello")
	var batch phase4EventBatch
	response, _ = server.request(t, http.MethodGet, "/api/v1/sessions/"+created.SessionID+"/events", nil, &batch)
	if response.StatusCode != http.StatusOK || len(batch.Events) < 2 {
		t.Fatalf("events response=%d batch=%+v", response.StatusCode, batch)
	}
	lastID := batch.Events[0].Seq
	request, _ := http.NewRequest(http.MethodGet, server.base+"/api/v1/sessions/"+created.SessionID+"/events/stream?after="+url.QueryEscape(strconv.FormatInt(batch.NextCursor, 10)), nil)
	request.Header.Set("Last-Event-ID", strconv.FormatInt(lastID, 10))
	ctx, cancel := context.WithCancel(request.Context())
	request = request.WithContext(ctx)
	streamResponse, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer streamResponse.Body.Close()
	got := newPhase4SSEReader(streamResponse.Body).next(t)
	cancel()
	if got != batch.Events[1].Seq || got <= lastID {
		t.Fatalf("Last-Event-ID did not override after: got=%d want=%d", got, batch.Events[1].Seq)
	}
}
