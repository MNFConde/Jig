package workflow

import (
	"context"
	"testing"
)

func TestContextCheckpointStoreRequiresPerCallStoreAndCopiesBytes(t *testing.T) {
	store := contextCheckpointStore{}
	if _, _, err := store.Get(context.Background(), "workflow"); err == nil {
		t.Fatal("checkpoint Get succeeded without a per-call store")
	}
	if err := store.Set(context.Background(), "workflow", []byte("checkpoint")); err == nil {
		t.Fatal("checkpoint Set succeeded without a per-call store")
	}

	callStore := newCallCheckpointStore()
	ctx := context.WithValue(context.Background(), checkpointStoreContextKey{}, callStore)
	if value, exists, err := store.Get(ctx, "missing"); err != nil || exists || value != nil {
		t.Fatalf("missing checkpoint = %q, exists=%t, err=%v", value, exists, err)
	}

	input := []byte("checkpoint")
	if err := store.Set(ctx, "workflow", input); err != nil {
		t.Fatal(err)
	}
	input[0] = 'X'
	first, exists, err := store.Get(ctx, "workflow")
	if err != nil || !exists || string(first) != "checkpoint" {
		t.Fatalf("stored checkpoint = %q, exists=%t, err=%v", first, exists, err)
	}
	first[0] = 'Y'
	second, exists, err := store.Get(ctx, "workflow")
	if err != nil || !exists || string(second) != "checkpoint" {
		t.Fatalf("checkpoint reads share mutable bytes: %q, exists=%t, err=%v", second, exists, err)
	}
}
