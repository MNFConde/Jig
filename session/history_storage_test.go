package session

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
)

func TestCompressionRoundTripRemapsSourcesAcrossForkAndAppendedMessages(t *testing.T) {
	ctx := context.Background()
	store, state := testStore(t)
	state, err := store.Append(ctx, state.ID, state.Revision, "first request")
	if err != nil {
		t.Fatal(err)
	}
	state, err = store.Append(ctx, state.ID, state.Revision, "second request")
	if err != nil {
		t.Fatal(err)
	}

	input, err := store.CompressionInput(ctx, state.ID, state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(input.Messages) != 2 || input.Messages[0] != "first request" || input.Messages[1] != "second request" {
		t.Fatalf("compression messages = %q", input.Messages)
	}
	if len(input.MessageSources) != 2 || input.MessageSources[0] <= 0 || input.MessageSources[1] <= input.MessageSources[0] {
		t.Fatalf("compression message sources = %v", input.MessageSources)
	}
	var originalContext []struct {
		Kind      string `json:"kind"`
		SourceSeq int64  `json:"source_seq"`
	}
	if err := json.Unmarshal(input.Context, &originalContext); err != nil {
		t.Fatal(err)
	}
	if len(originalContext) != 2 || originalContext[0].Kind != "user" || originalContext[0].SourceSeq != input.MessageSources[0] || originalContext[1].SourceSeq != input.MessageSources[1] {
		t.Fatalf("synthesized compression context = %s", input.Context)
	}

	summaryContext, err := json.Marshal([]struct {
		Text      string  `json:"text"`
		Kind      string  `json:"kind"`
		SummaryID string  `json:"summary_id"`
		Sources   []int64 `json:"sources"`
	}{{Text: "condensed request", Kind: "summary", SummaryID: "summary-one", Sources: input.MessageSources}})
	if err != nil {
		t.Fatal(err)
	}
	compressed, err := store.Compress(ctx, state.ID, state.Revision, "summary-one", "condensed request", summaryContext)
	if err != nil {
		t.Fatal(err)
	}
	if compressed.Revision != state.Revision+1 || compressed.Status != state.Status || compressed.CheckpointID == state.CheckpointID {
		t.Fatalf("compressed state = %+v", compressed)
	}
	sources, err := store.Sources(ctx, state.ID, "summary-one")
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 || sources[0].Seq != input.MessageSources[0] || sources[0].Text != "first request" || sources[1].Seq != input.MessageSources[1] || sources[1].Text != "second request" {
		t.Fatalf("summary sources = %+v", sources)
	}
	if _, err := store.Compress(ctx, state.ID, compressed.Revision, "summary-one", "duplicate", summaryContext); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate summary ID = %v, want ErrInvalid", err)
	}

	forked, err := store.Fork(ctx, compressed.ID, compressed.Revision, compressed.CheckpointID, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	forkClaim, err := store.Claim(ctx, forked.ID, forked.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(forkClaim.Messages) != 2 || forkClaim.Messages[0] != "first request" || forkClaim.Messages[1] != "second request" {
		t.Fatalf("fork messages = %q", forkClaim.Messages)
	}
	var remapped []struct {
		Kind    string  `json:"kind"`
		Sources []int64 `json:"sources"`
	}
	if err := json.Unmarshal(forkClaim.Context, &remapped); err != nil {
		t.Fatal(err)
	}
	if len(remapped) != 1 || remapped[0].Kind != "summary" || len(remapped[0].Sources) != 2 || remapped[0].Sources[0] != 1 || remapped[0].Sources[1] != 2 {
		t.Fatalf("fork context sources = %s", forkClaim.Context)
	}
	if err := forkClaim.Close(); err != nil {
		t.Fatal(err)
	}
	forkSources, err := store.Sources(ctx, forked.ID, "summary-one")
	if err != nil {
		t.Fatal(err)
	}
	if len(forkSources) != 2 || forkSources[0] != (MessageSource{Seq: 1, Text: "first request"}) || forkSources[1] != (MessageSource{Seq: 2, Text: "second request"}) {
		t.Fatalf("fork summary sources = %+v", forkSources)
	}

	advance, err := store.Claim(ctx, compressed.ID, compressed.Revision)
	if err != nil {
		t.Fatal(err)
	}
	paused, err := advance.CommitWithContext(ctx, "paused", []byte("graph"), advance.Context, []Event{{Type: "step_paused"}})
	if err != nil {
		t.Fatal(err)
	}
	appended, err := store.Append(ctx, paused.ID, paused.Revision, "third request")
	if err != nil {
		t.Fatal(err)
	}
	pausedInput, err := store.CompressionInput(ctx, appended.ID, appended.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(pausedInput.Messages) != 3 || pausedInput.Messages[2] != "third request" {
		t.Fatalf("paused compression messages = %q", pausedInput.Messages)
	}
	var pausedContext []struct {
		Text      string  `json:"text"`
		Kind      string  `json:"kind"`
		SummaryID string  `json:"summary_id"`
		SourceSeq int64   `json:"source_seq"`
		Sources   []int64 `json:"sources"`
	}
	if err := json.Unmarshal(pausedInput.Context, &pausedContext); err != nil {
		t.Fatal(err)
	}
	if len(pausedContext) != 2 || pausedContext[0].Kind != "summary" || pausedContext[0].SummaryID != "summary-one" || pausedContext[1].Kind != "user" || pausedContext[1].Text != "third request" || pausedContext[1].SourceSeq != pausedInput.MessageSources[2] {
		t.Fatalf("paused compression context = %s", pausedInput.Context)
	}
}

func TestCompressionInputRejectsEmptyStaleAndTerminalSessions(t *testing.T) {
	ctx := context.Background()
	store, state := testStore(t)
	if _, err := store.CompressionInput(ctx, state.ID, state.Revision); !errors.Is(err, ErrInvalid) {
		t.Fatalf("compress empty session = %v, want ErrInvalid", err)
	}
	state, err := store.Append(ctx, state.ID, state.Revision, "request")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CompressionInput(ctx, state.ID, state.Revision-1); !errors.Is(err, ErrConflict) {
		t.Fatalf("compress stale revision = %v, want ErrConflict", err)
	}
	advance, err := store.Claim(ctx, state.ID, state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	completed, err := advance.Commit(ctx, "completed", nil, []Event{{Type: "workflow_completed"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CompressionInput(ctx, completed.ID, completed.Revision); !errors.Is(err, ErrInvalid) {
		t.Fatalf("compress completed session = %v, want ErrInvalid", err)
	}
}

func TestCompressRejectsInvalidContextWithoutChangingSession(t *testing.T) {
	ctx := context.Background()
	store, state := testStore(t)
	state, err := store.Append(ctx, state.ID, state.Revision, "request")
	if err != nil {
		t.Fatal(err)
	}
	events, err := store.Events(ctx, state.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	messageSeq := events[len(events)-1].Seq
	validContext, err := json.Marshal([]struct {
		Text      string  `json:"text"`
		Kind      string  `json:"kind"`
		SummaryID string  `json:"summary_id"`
		Sources   []int64 `json:"sources"`
	}{{Text: "summary", Kind: "summary", SummaryID: "candidate", Sources: []int64{messageSeq}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		id   string
		data []byte
	}{
		{name: "missing summary", id: "candidate", data: []byte(`[]`)},
		{name: "duplicate source", id: "candidate", data: []byte(`[{"kind":"summary","summary_id":"candidate","sources":[2,2]}]`)},
		{name: "non-message source", id: "candidate", data: []byte(`[{"kind":"summary","summary_id":"candidate","sources":[1]}]`)},
		{name: "invalid JSON", id: "candidate", data: []byte(`{`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := store.Compress(ctx, state.ID, state.Revision, tc.id, "summary", tc.data); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Compress() = %v, want ErrInvalid", err)
			}
		})
	}
	if _, err := store.Compress(ctx, state.ID, state.Revision-1, "candidate", "summary", validContext); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale Compress() = %v, want ErrConflict", err)
	}
	advance, err := store.Claim(ctx, state.ID, state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Compress(ctx, state.ID, state.Revision, "candidate", "summary", validContext); !errors.Is(err, ErrConflict) {
		t.Fatalf("Compress() with active owner = %v, want ErrConflict", err)
	}
	if err := advance.Close(); err != nil {
		t.Fatal(err)
	}
	unchanged, err := store.Status(ctx, state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Revision != state.Revision || unchanged.CheckpointID != state.CheckpointID {
		t.Fatalf("invalid compression changed state: %+v", unchanged)
	}
	allEvents, err := store.Events(ctx, state.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range allEvents {
		if event.Type == "context_compressed" {
			t.Fatalf("invalid compression persisted event: %+v", event)
		}
	}
}

func TestConcurrentCompressionAtSameRevisionCommitsOnlyOnce(t *testing.T) {
	ctx := context.Background()
	store, state := testStore(t)
	state, err := store.Append(ctx, state.ID, state.Revision, "request")
	if err != nil {
		t.Fatal(err)
	}
	events, err := store.Events(ctx, state.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	sourceSeq := events[len(events)-1].Seq

	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for _, summaryID := range []string{"summary-a", "summary-b"} {
		workers.Add(1)
		go func(summaryID string) {
			defer workers.Done()
			<-start
			contextData, err := json.Marshal([]struct {
				Text      string  `json:"text"`
				Kind      string  `json:"kind"`
				SummaryID string  `json:"summary_id"`
				Sources   []int64 `json:"sources"`
			}{{Text: summaryID, Kind: "summary", SummaryID: summaryID, Sources: []int64{sourceSeq}}})
			if err != nil {
				results <- err
				return
			}
			_, err = store.Compress(ctx, state.ID, state.Revision, summaryID, summaryID, contextData)
			results <- err
		}(summaryID)
	}
	close(start)
	workers.Wait()
	close(results)

	succeeded, conflicted := 0, 0
	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrConflict):
			conflicted++
		default:
			t.Errorf("concurrent Compress() = %v, want success or ErrConflict", err)
		}
	}
	if succeeded != 1 || conflicted != 1 {
		t.Fatalf("concurrent compression results: success=%d conflict=%d", succeeded, conflicted)
	}
	got, err := store.Status(ctx, state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != state.Revision+1 {
		t.Fatalf("revision after concurrent compression = %d, want %d", got.Revision, state.Revision+1)
	}
	allEvents, err := store.Events(ctx, state.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	compressionEvents := 0
	for _, event := range allEvents {
		if event.Type == "context_compressed" {
			compressionEvents++
		}
	}
	if compressionEvents != 1 {
		t.Fatalf("persisted %d compression events, want exactly one", compressionEvents)
	}
}
