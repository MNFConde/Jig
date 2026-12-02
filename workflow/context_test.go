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
		{Text: "old summary", Kind: ContextSummary, SummaryID: "old", Sources: []int64{2, 5}},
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
}
