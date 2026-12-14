package core

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"jig/session"
	"jig/workflow"
)

func TestExternalLoopReplay(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	store, err := session.Open(ctx, filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Publish(ctx, "v", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	st, err := store.Create(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	for range 2 {
		a, err := store.Claim(ctx, st.ID, st.Revision)
		if err != nil {
			t.Fatal(err)
		}
		run := journalAgent(a, func(context.Context, workflow.AgentInput) (string, error) { calls++; return fmt.Sprint(calls), nil })
		for _, want := range []string{"1", "2"} {
			got, err := run(ctx, workflow.AgentInput{Step: 1, NodeID: "work"})
			if err != nil || got != want {
				t.Fatalf("got %s want %s: %v", got, want, err)
			}
		}
		a.Close()
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}
