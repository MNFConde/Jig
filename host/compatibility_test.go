//go:build linux || darwin

package host

import (
	"os"
	"path/filepath"
	"testing"

	"jig/core"
)

func TestRestoredHostKeepsPublishedVersion(t *testing.T) {
	dir, state, restored := privateRoot(t), privateRoot(t), privateRoot(t)
	first := &fixture{}
	old := launchFixture(t, dir, state, first)
	start := startRequest(old)
	id := send(t, old, "/v1/start", &start, 202)["session_id"].(string)
	next := waitState(t, old, id, "paused")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// Cold backup after closing both the core and ledger connections.
	data, err := os.ReadFile(filepath.Join(state, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(restored, "sessions.db")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if legacy, err := core.Open(t.Context(), path); err == nil {
		legacy.Close()
		t.Fatal("legacy engine opened a hosted backup")
	}
	f := &generatedRemote{valid: true}
	// The remote service survives the host restart and never reissues session IDs.
	f.calls.Store(first.calls.Load())
	h, err := open(t.Context(), dir, restored, core.DefaultWorkflow(), nil, func() remote { return f })
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if h.version == start.Workflow {
		t.Fatal("unchanged version")
	}
	if send(t, h, "/v1/start", &start, 202)["session_id"] != id {
		t.Fatal("lost request mapping")
	}
	start.ID = "stale"
	send(t, h, "/v1/start", &start, 409)
	send(t, h, "/v1/sessions/"+id+"/continue", &next, 202)
	waitState(t, h, id, "completed")
	fresh := startRequest(h)
	fresh.ID = "fresh"
	other := send(t, h, "/v1/start", &fresh, 202)["session_id"].(string)
	waitState(t, h, other, "completed")
	for sid, want := range map[string]string{id: start.Workflow, other: h.version} {
		status := send(t, h, "/v1/sessions/"+sid+"?workspace_id="+h.id, nil, 200)
		if status["workflow_version"] != want {
			t.Fatalf("wrong workflow for %s: %v", sid, status)
		}
	}
}
