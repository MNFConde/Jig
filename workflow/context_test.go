package workflow

import (
	"reflect"
	"testing"
)

func TestCompressContextFlattensSourcesAndPreservesAgentMessages(t *testing.T) {
	input := []ContextMessage{
		{Text: "same text", Kind: ContextUser, SourceSeq: 2},
		{Text: "planner response", Kind: ContextAgent},
		{Text: "same text", Kind: ContextUser, SourceSeq: 5},
		{Text: "old summary", Kind: ContextSummary, SummaryID: "old", Sources: []int64{5, 2, 5}},
		{Text: "review response", Kind: ContextAgent},
	}
	got, sources, err := CompressContext(input, "new", "caller summary")
	if err != nil {
		t.Fatal(err)
	}
	want := []ContextMessage{
		{Text: "caller summary", Kind: ContextSummary, SummaryID: "new", Sources: []int64{2, 5}},
		{Text: "planner response", Kind: ContextAgent},
		{Text: "review response", Kind: ContextAgent},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("compressed context = %#v, want %#v", got, want)
	}
	if !reflect.DeepEqual(sources, []int64{2, 5}) {
		t.Fatalf("sources = %v, want [2 5]", sources)
	}
}

func TestCompressContextRejectsInvalidSummaryAndSourceSequences(t *testing.T) {
	cases := []struct {
		name     string
		messages []ContextMessage
		summary  string
		id       string
	}{
		{name: "blank summary ID", id: " ", summary: "summary", messages: []ContextMessage{{Text: "input", Kind: ContextUser, SourceSeq: 1}}},
		{name: "blank summary text", id: "id", summary: "\t\n", messages: []ContextMessage{{Text: "input", Kind: ContextUser, SourceSeq: 1}}},
		{name: "zero user source", id: "id", summary: "summary", messages: []ContextMessage{{Text: "input", Kind: ContextUser, SourceSeq: 0}}},
		{name: "negative user source", id: "id", summary: "summary", messages: []ContextMessage{{Text: "input", Kind: ContextUser, SourceSeq: -1}}},
		{name: "zero prior summary source", id: "id", summary: "summary", messages: []ContextMessage{{Text: "old", Kind: ContextSummary, Sources: []int64{0}}}},
		{name: "negative prior summary source", id: "id", summary: "summary", messages: []ContextMessage{{Text: "old", Kind: ContextSummary, Sources: []int64{-2}}}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if _, _, err := CompressContext(test.messages, test.id, test.summary); err == nil {
				t.Fatal("CompressContext accepted invalid summary metadata")
			}
		})
	}
}

func TestCompressContextRejectsMissingProvenance(t *testing.T) {
	cases := []struct {
		name     string
		messages []ContextMessage
	}{
		{name: "legacy user message", messages: []ContextMessage{{Text: "text", Kind: ContextUser}}},
		{name: "summary without leaves", messages: []ContextMessage{{Text: "summary", Kind: ContextSummary}}},
		{name: "no user context", messages: []ContextMessage{{Text: "agent output", Kind: ContextAgent}}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if _, _, err := CompressContext(test.messages, "id", "summary"); err == nil {
				t.Fatal("CompressContext accepted missing source provenance")
			}
		})
	}
}

func TestLegacyContextRequiresUniqueMessageIdentity(t *testing.T) {
	unique, err := reconstructLegacyContext([]string{"user", "agent output"}, []string{"user"}, []int64{7})
	if err != nil || len(unique) != 2 || unique[0].Kind != ContextUser || unique[0].SourceSeq != 7 || unique[1].Kind != ContextAgent {
		t.Fatalf("unique legacy mapping=%+v err=%v", unique, err)
	}
	if _, err := reconstructLegacyContext([]string{"same", "same"}, []string{"same"}, []int64{7}); err == nil {
		t.Fatal("ambiguous legacy user/agent text was assigned a guessed source index")
	}
	if _, err := reconstructLegacyContext([]string{"agent output"}, []string{"missing"}, []int64{7}); err == nil {
		t.Fatal("missing legacy user text was assigned a source index")
	}
	if _, err := reconstructLegacyContext([]string{"user"}, []string{"user"}, nil); err == nil {
		t.Fatal("legacy reconstruction accepted an incomplete source map")
	}
}

func TestContextMetadataHelpersPreserveIdentityAndCopies(t *testing.T) {
	messages := []ContextMessage{
		{Text: "one", Kind: ContextUser, SourceSeq: 1},
		{Text: "summary", Kind: ContextSummary, Sources: []int64{2, 3}},
		{Text: "agent", Kind: ContextAgent},
	}
	if got, want := contextTexts(messages), []string{"one", "summary", "agent"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("context text projection = %v, want %v", got, want)
	}
	if got := contextSourceSet(messages); !reflect.DeepEqual(got, map[int64]bool{1: true, 2: true, 3: true}) {
		t.Fatalf("context source set = %v", got)
	}
	if sourceSeqAt([]int64{4, 9}, 1) != 9 || sourceSeqAt([]int64{4, 9}, -1) != 0 || sourceSeqAt([]int64{4, 9}, 2) != 0 {
		t.Fatal("source sequence lookup did not handle valid and out-of-range indexes")
	}
	if minInt(2, 5) != 2 || minInt(5, 2) != 2 {
		t.Fatal("minimum helper returned an unexpected bound")
	}

	if clonedNil := cloneInt64s(nil); clonedNil != nil {
		t.Fatalf("cloneInt64s(nil) = %#v, want nil", clonedNil)
	}
	original := []int64{4, 9}
	cloned := cloneInt64s(original)
	cloned[0] = 99
	if original[0] != 4 {
		t.Fatal("cloneInt64s shares its backing array with the input")
	}
}
