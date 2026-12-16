//go:build linux || darwin

package host

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"jig/core"
)

func TestWorkflowCatalog(t *testing.T) {
	dir, state := privateRoot(t), privateRoot(t)
	f := &fixture{}
	h := launchFixture(t, dir, state, f)
	defer func() { h.Close() }()
	call := func(op, body string, want int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		h.handler().ServeHTTP(w, httptest.NewRequest(method, "/v1/workflows"+op, strings.NewReader(body)))
		var out map[string]any
		if w.Code != want || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%s: %d %s", op, w.Code, w.Body.String())
		}
		return out
	}
	query := "?workspace_id=" + h.id
	call("", "", 403)
	call(query+"&workflow_id=unknown", "", 409)
	original := call(query+"&workflow_id="+h.version, "", 200)
	data, _ := json.Marshal(original)
	draft := strings.Replace(string(data), "Inspect", "Review", 1)
	pub := "/publish" + query
	call(pub, "{", 400)
	call(pub, strings.Repeat(" ", (1<<20)+1), 400)
	call(pub, strings.Replace(draft, "{", `{"simulation":"mock-v1",`, 1), 400)
	version := call("/validate"+query, draft, 200)["workflow_version"].(string)
	if version == h.version || len(call(query, "", 200)["workflows"].([]any)) != 1 {
		t.Fatal("validation published a version")
	}
	// Fail after inserting the snapshot to verify rollback before a retry.
	if _, err := h.db.Exec("CREATE TRIGGER fail_publish BEFORE UPDATE OF active_version ON store_state BEGIN SELECT RAISE(ABORT,'test'); END"); err != nil {
		t.Fatal(err)
	}
	call(pub, draft, 503)
	if len(call(query, "", 200)["workflows"].([]any)) != 1 {
		t.Fatal("partial publish")
	}
	if _, err := h.db.Exec("DROP TRIGGER fail_publish"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if call(pub, draft, 200)["workflow_version"] != version {
			t.Fatal("unexpected version")
		}
	}
	call(pub, "bad", 400)
	if len(call(query, "", 200)["workflows"].([]any)) != 2 {
		t.Fatal("unexpected catalog")
	}
	q := startRequest(h)
	q.Workflow = version
	send(t, h, "/v1/start", &q, 409)
	q.Selected = true
	id := send(t, h, "/v1/start", &q, 202)["session_id"].(string)
	next := waitState(t, h, id, "paused")
	call(pub, strings.Replace(draft, "Review", "Changed", 1), 200)
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = launchFixture(t, dir, state, f)
	if len(call(query, "", 200)["workflows"].([]any)) != 3 {
		t.Fatal("lost catalog")
	}
	send(t, h, "/v1/sessions/"+id+"/continue", &next, 202)
	waitState(t, h, id, "completed")
	if send(t, h, "/v1/sessions/"+id+query, nil, 200)["workflow_version"] != version {
		t.Fatal("version drift")
	}
	call(pub, string(core.DefaultWorkflow()), 200)
	generated := call(query, "", 200)["workflows"].([]any)[0].(map[string]any)
	if generated["label"] != "plan" {
		t.Fatal(generated)
	}
	if err := h.db.Close(); err != nil {
		t.Fatal(err)
	}
	call(query, "", 503)
}
