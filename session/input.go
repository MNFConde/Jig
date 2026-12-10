package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

var ErrClarificationRequired = errors.New("clarification_required: reply using the session input operation")

type Clarification struct {
	Seq   int64  `json:"seq"`
	Text  string `json:"text"`
	Scope string `json:"scope"`
}

type InputTurn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type InputDecision struct {
	Kind string
	Text string
}

type InputResult struct {
	Kind     string   `json:"kind"`
	Session  Session  `json:"session"`
	Recovery []string `json:"recovery"`
}

type inputEvent struct {
	Text    string `json:"text,omitempty"`
	Scope   string `json:"scope,omitempty"`
	ReplyTo int64  `json:"reply_to,omitempty"`
	Derived bool   `json:"derived,omitempty"`
}

func inputData(data inputEvent) json.RawMessage {
	raw, _ := json.Marshal(data)
	return raw
}

func readClarification(ctx context.Context, q *sql.Tx, id string) (*Clarification, error) {
	var seq int64
	var kind string
	var raw []byte
	err := q.QueryRowContext(ctx, `SELECT seq,event_type,data FROM events WHERE session_id=?
		AND event_type IN ('clarification_requested','clarification_resolved','session_rewound')
		ORDER BY seq DESC LIMIT 1`, id).Scan(&seq, &kind, &raw)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && kind != "clarification_requested") {
		return nil, nil
	}
	if err != nil {
		return nil, databaseError("read waiting clarification", err)
	}
	var data inputEvent
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	return &Clarification{Seq: seq, Text: data.Text, Scope: data.Scope}, nil
}

// SubmitInput serializes classification with workflow advance without holding a
// database transaction across the model request. Only a completed turn commits.
func (s *Store) SubmitInput(ctx context.Context, id string, expected int64, text string, decide func(Session, []InputTurn) (InputDecision, error)) (InputResult, error) {
	if err := checkContext(ctx); err != nil {
		return InputResult{}, err
	}
	if s == nil || s.db == nil || !validID(id) || expected < 0 || text == "" {
		return InputResult{}, invalid("valid session ID, revision and text are required")
	}
	lock, err := s.lockSessionID(id)
	if err != nil {
		return InputResult{}, err
	}
	defer lock.Close()
	state, err := s.Status(ctx, id)
	if err != nil {
		return InputResult{}, err
	}
	if state.Revision != expected {
		return InputResult{}, ErrConflict
	}
	if state.Status == "pending_confirmation" {
		return InputResult{}, ErrPending
	}
	if state.Status == "failed" || state.Status == "completed" {
		return InputResult{}, invalid("terminal session cannot accept input")
	}
	var owner string
	if err := s.db.QueryRowContext(ctx, `SELECT owner_token FROM sessions WHERE session_id=?`, id).Scan(&owner); err != nil {
		return InputResult{}, databaseError("read input session owner", err)
	}
	if owner != "" {
		return InputResult{}, ErrConflict
	}
	var turns []InputTurn
	workflowReply := state.Clarification != nil && state.Clarification.Scope == "workflow"
	decision := InputDecision{Kind: "task"}
	if !workflowReply {
		turns, err = s.inputTurns(ctx, id)
		if err != nil {
			return InputResult{}, err
		}
		decision, err = decide(state, turns)
		if err != nil {
			return InputResult{Session: state}, err
		}
	}
	return s.commitInput(ctx, state, text, decision, workflowReply)
}

func (s *Store) inputTurns(ctx context.Context, id string) ([]InputTurn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT event_type,data FROM events WHERE session_id=?
		AND seq > COALESCE((SELECT MAX(seq) FROM events WHERE session_id=? AND event_type='session_rewound'),0)
		AND event_type IN ('message','input_message','conversation_reply','clarification_requested') ORDER BY seq DESC LIMIT 20`, id, id)
	if err != nil {
		return nil, databaseError("read recent input turns", err)
	}
	defer rows.Close()
	var turns []InputTurn
	for rows.Next() {
		var kind string
		var raw []byte
		if err := rows.Scan(&kind, &raw); err != nil {
			return nil, err
		}
		var data inputEvent
		if err := json.Unmarshal(raw, &data); err != nil {
			return nil, err
		}
		role := "user"
		if kind == "conversation_reply" || kind == "clarification_requested" {
			role = "assistant"
		}
		turns = append(turns, InputTurn{Role: role, Text: data.Text})
	}
	for i, j := 0, len(turns)-1; i < j; i, j = i+1, j-1 {
		turns[i], turns[j] = turns[j], turns[i]
	}
	return turns, rows.Err()
}

func (s *Store) commitInput(ctx context.Context, state Session, text string, decision InputDecision, workflowReply bool) (InputResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return InputResult{}, databaseError("begin input commit", err)
	}
	defer tx.Rollback()
	updated, err := updateRevisionTx(ctx, tx, state.ID, state.Revision, `owner_token = ''`)
	if err != nil {
		return InputResult{}, err
	}
	var replyTo int64
	if state.Clarification != nil {
		replyTo = state.Clarification.Seq
	}
	kind := "input_message"
	var events []Event
	if decision.Kind == "task" {
		kind = "message"
		taskText := decision.Text
		if workflowReply {
			taskText = "Clarification question: " + state.Clarification.Text + "\nUser reply: " + text
		}
		if taskText != "" && taskText != text {
			events = append(events, Event{Type: "input_message", Data: inputData(inputEvent{Text: text, ReplyTo: replyTo})})
			text = taskText
		}
	}
	events = append(events, Event{Type: kind, Data: inputData(inputEvent{Text: text, ReplyTo: replyTo, Derived: len(events) != 0})})
	recovery := []string{}
	if replyTo != 0 {
		events = append(events, Event{Type: "clarification_resolved", Data: inputData(inputEvent{ReplyTo: replyTo})})
	}
	switch decision.Kind {
	case "clarification":
		events = append(events, Event{Type: "clarification_requested", Data: inputData(inputEvent{Text: decision.Text, Scope: "input", ReplyTo: replyTo})})
		recovery = append(recovery, "reply")
	case "conversation":
		events = append(events, Event{Type: "conversation_reply", Data: inputData(inputEvent{Text: decision.Text, ReplyTo: replyTo})})
	case "task":
		if workflowReply {
			recovery = append(recovery, "continue")
		} else {
			recovery = append(recovery, "run")
		}
	default:
		return InputResult{}, invalid("unsupported input decision")
	}
	if err := appendEventsTx(ctx, tx, updated, events); err != nil {
		return InputResult{}, err
	}
	updated.Clarification, err = readClarification(ctx, tx, updated.ID)
	if err != nil {
		return InputResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return InputResult{}, databaseError("commit input", err)
	}
	return InputResult{Kind: decision.Kind, Session: updated, Recovery: recovery}, nil
}
