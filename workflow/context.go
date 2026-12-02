package workflow

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ContextMessage identifies which persisted user message contributes text to
// the model context. Agent messages have KindAgent and no source event. A
// summary carries the original user message event sequences it represents.
// This metadata is stored beside graphState.Messages; it must never be inferred
// from message text because identical text can occur more than once.
type ContextMessage struct {
	Text      string             `json:"text"`
	Kind      ContextMessageKind `json:"kind"`
	SourceSeq int64              `json:"source_seq,omitempty"`
	SummaryID string             `json:"summary_id,omitempty"`
	Sources   []int64            `json:"sources,omitempty"`
}

// ContextMessageKind distinguishes user-authored context from model output.
type ContextMessageKind string

const (
	ContextUser    ContextMessageKind = "user"
	ContextAgent   ContextMessageKind = "agent"
	ContextSummary ContextMessageKind = "summary"
)

// CompressContext replaces all user-authored context entries with one
// caller-supplied summary at the first replaced entry's position. Agent output
// stays in its original order. The returned source list contains original
// message event sequences, flattened through previous summaries.
func CompressContext(messages []ContextMessage, summaryID, summaryText string) ([]ContextMessage, []int64, error) {
	if strings.TrimSpace(summaryID) == "" || strings.TrimSpace(summaryText) == "" {
		return nil, nil, errors.New("summary ID and text are required")
	}
	var sources []int64
	seen := make(map[int64]struct{})
	first := -1
	for i, message := range messages {
		if message.Kind != ContextUser && message.Kind != ContextSummary {
			continue
		}
		if first < 0 {
			first = i
		}
		if message.Kind == ContextUser {
			if message.SourceSeq <= 0 {
				return nil, nil, fmt.Errorf("user context at index %d has no source event sequence", i)
			}
			if _, ok := seen[message.SourceSeq]; !ok {
				seen[message.SourceSeq] = struct{}{}
				sources = append(sources, message.SourceSeq)
			}
			continue
		}
		if len(message.Sources) == 0 {
			return nil, nil, fmt.Errorf("summary context at index %d has no source events", i)
		}
		for _, seq := range message.Sources {
			if seq <= 0 {
				return nil, nil, fmt.Errorf("summary context at index %d has invalid source sequence %d", i, seq)
			}
			if _, ok := seen[seq]; !ok {
				seen[seq] = struct{}{}
				sources = append(sources, seq)
			}
		}
	}
	if first < 0 {
		return nil, nil, errors.New("no user context is available to compress")
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i] < sources[j] })
	compressed := make([]ContextMessage, 0, len(messages)+1)
	inserted := false
	for i, message := range messages {
		if message.Kind == ContextUser || message.Kind == ContextSummary {
			if !inserted && i >= first {
				compressed = append(compressed, ContextMessage{
					Text: summaryText, Kind: ContextSummary,
					SummaryID: summaryID, Sources: append([]int64(nil), sources...),
				})
				inserted = true
			}
			continue
		}
		compressed = append(compressed, message)
	}
	return compressed, sources, nil
}

func reconstructLegacyContext(messages, users []string, sourceSeqs []int64) ([]ContextMessage, error) {
	if len(users) != len(sourceSeqs) {
		return nil, errors.New("legacy user messages do not have a complete source map")
	}
	positions := make([]int, len(users))
	var solution []int
	count := 0
	var visit func(userIndex, messageIndex int)
	visit = func(userIndex, messageIndex int) {
		if count > 1 {
			return
		}
		if userIndex == len(users) {
			if count == 0 {
				solution = append([]int(nil), positions...)
			}
			count++
			return
		}
		for i := messageIndex; i < len(messages); i++ {
			if messages[i] == users[userIndex] {
				positions[userIndex] = i
				visit(userIndex+1, i+1)
			}
		}
	}
	visit(0, 0)
	if count != 1 {
		return nil, errors.New("legacy checkpoint message provenance is ambiguous")
	}
	result := make([]ContextMessage, len(messages))
	for i, message := range messages {
		result[i] = ContextMessage{Text: message, Kind: ContextAgent}
	}
	for i, position := range solution {
		result[position] = ContextMessage{Text: users[i], Kind: ContextUser, SourceSeq: sourceSeqs[i]}
	}
	return result, nil
}

func appendStateMessage(state *graphState, message string, kind ContextMessageKind) {
	wasAligned := len(state.Context) == len(state.Messages)
	state.Messages = append(state.Messages, message)
	if wasAligned {
		state.Context = append(state.Context, ContextMessage{Text: message, Kind: kind})
	}
}

func cloneContextMessages(values []ContextMessage) []ContextMessage {
	if values == nil {
		return nil
	}
	result := make([]ContextMessage, len(values))
	for i, item := range values {
		item.Sources = append([]int64(nil), item.Sources...)
		result[i] = item
	}
	return result
}

func contextTexts(values []ContextMessage) []string {
	result := make([]string, len(values))
	for i, item := range values {
		result[i] = item.Text
	}
	return result
}

func contextSourceSet(values []ContextMessage) map[int64]bool {
	result := make(map[int64]bool)
	for _, item := range values {
		if item.Kind == ContextUser && item.SourceSeq > 0 {
			result[item.SourceSeq] = true
		}
		for _, seq := range item.Sources {
			if seq > 0 {
				result[seq] = true
			}
		}
	}
	return result
}

func sourceSeqAt(values []int64, index int) int64 {
	if index >= 0 && index < len(values) {
		return values[index]
	}
	return 0
}

func cloneInt64s(values []int64) []int64 {
	if values == nil {
		return nil
	}
	return append([]int64(nil), values...)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
