package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

type Checkpoint struct {
	ID       string `json:"checkpoint_id"`
	Revision int64  `json:"revision"`
	Status   string `json:"status"`
	Current  bool   `json:"current"`
}

type MessageSource struct {
	Seq  int64  `json:"seq"`
	Text string `json:"text"`
}

type CompressionSnapshot struct {
	Session        Session
	Checkpoint     []byte
	Messages       []string
	MessageSources []int64
	Context        []byte
	Plan           []PlanStep
	PlanResponse   string
	PlanContext    string
}

type messageSourceEvent struct {
	seq  int64
	text string
}

type checkpointContext struct {
	Graph    []byte
	Messages []string
	Context  []byte
	Status   string
}

func (s *Store) Checkpoints(ctx context.Context, id string) ([]Checkpoint, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil || !validID(id) {
		return nil, invalid("store and valid session ID are required")
	}
	state, err := readSession(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT checkpoint_id,revision,status FROM checkpoints WHERE session_id=? ORDER BY revision,checkpoint_id`, id)
	if err != nil {
		return nil, databaseError("list checkpoints", err)
	}
	defer rows.Close()
	result := []Checkpoint{}
	for rows.Next() {
		var item Checkpoint
		if err := rows.Scan(&item.ID, &item.Revision, &item.Status); err != nil {
			return nil, databaseError("read checkpoint", err)
		}
		item.Current = item.ID == state.CheckpointID
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, databaseError("iterate checkpoints", err)
	}
	return result, nil
}

func (s *Store) Rewind(ctx context.Context, id string, expected int64, checkpointID string) (Session, error) {
	if err := checkContext(ctx); err != nil {
		return Session{}, err
	}
	if s == nil || s.db == nil || !validID(id) || !validID(checkpointID) || expected < 0 {
		return Session{}, invalid("store, session, checkpoint, and revision are required")
	}
	lock, err := s.lockSessionID(id)
	if err != nil {
		return Session{}, err
	}
	defer lock.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, databaseError("begin rewind", err)
	}
	defer tx.Rollback()
	state, err := readSessionTx(ctx, tx, id)
	if err != nil {
		return Session{}, err
	}
	if state.Revision != expected {
		return Session{}, ErrConflict
	}
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT owner_token FROM sessions WHERE session_id=?`, id).Scan(&owner); err != nil {
		return Session{}, databaseError("read rewind owner", err)
	}
	if owner != "" {
		return Session{}, ErrConflict
	}
	var unresolved int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM action_journal WHERE session_id=? AND has_result=0`, id).Scan(&unresolved); err != nil {
		return Session{}, databaseError("check rewind actions", err)
	}
	if unresolved > 0 {
		return Session{}, ErrPending
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM action_journal WHERE session_id=? AND has_result=0`, id).Scan(&unresolved); err != nil {
		return Session{}, databaseError("check selected checkpoint actions", err)
	}
	if unresolved > 0 {
		return Session{}, ErrPending
	}
	var saved checkpointContext
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT graph,messages,context,status FROM checkpoints WHERE session_id=? AND checkpoint_id=?`, id, checkpointID).Scan(&saved.Graph, &raw, &saved.Context, &saved.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, databaseError("read rewind checkpoint", err)
	}
	if err = json.Unmarshal(raw, &saved.Messages); err != nil {
		return Session{}, fmt.Errorf("decode checkpoint messages: %w", err)
	}
	var boundary int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM events WHERE session_id=?`, id).Scan(&boundary); err != nil {
		return Session{}, databaseError("read rewind event boundary", err)
	}
	newID, err := randomID()
	if err != nil {
		return Session{}, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE sessions SET revision=revision+1,checkpoint_id=?,status=?,updated_at=? WHERE session_id=? AND revision=? AND owner_token=''`, newID, saved.Status, timestampNow(), id, expected)
	if err != nil {
		return Session{}, databaseError("update rewind pointer", err)
	}
	count, err := res.RowsAffected()
	if err != nil {
		return Session{}, databaseError("check rewind pointer", err)
	}
	if count != 1 {
		return Session{}, ErrConflict
	}
	encoded, _ := json.Marshal(saved.Messages)
	if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoints(session_id,checkpoint_id,revision,graph,event_seq,messages,context,status) VALUES(?,?,?,?,?,?,?,?)`, id, newID, expected+1, saved.Graph, boundary, encoded, saved.Context, saved.Status); err != nil {
		return Session{}, databaseError("save rewind checkpoint", err)
	}
	// A hosted initial checkpoint predates planning. Its plan and split
	// replies were produced on the discarded branch, including step zero.
	pattern := "agent:[1-9]*:*"
	if s.hosted {
		pattern = "agent:*"
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO action_journal(session_id,initial_checkpoint_id,action_key,result,has_result,retry_authorized)
		SELECT session_id,?,action_key,
            CASE WHEN action_key GLOB ? THEN NULL ELSE result END,
            CASE WHEN action_key GLOB ? THEN 0 ELSE has_result END,
            retry_authorized
        FROM action_journal WHERE session_id=? AND initial_checkpoint_id=?`, newID, pattern, pattern, id, checkpointID); err != nil {
		return Session{}, databaseError("preserve rewound checkpoint actions", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoint_plans(session_id,checkpoint_id,workflow_version,steps,plan_response,plan_context)
		SELECT session_id,?,workflow_version,steps,plan_response,plan_context FROM checkpoint_plans WHERE session_id=? AND checkpoint_id=? AND ?`, newID, id, checkpointID, !s.hosted || len(saved.Graph) > 0); err != nil {
		return Session{}, databaseError("restore rewind checkpoint plan", err)
	}
	state.Revision++
	state.CheckpointID = newID
	state.Status = saved.Status
	state.Clarification = nil
	data, _ := json.Marshal(map[string]any{"checkpoint_id": checkpointID, "restored_checkpoint_id": newID})
	if err := appendEventsTx(ctx, tx, state, []Event{{Type: "session_rewound", Data: data}}); err != nil {
		return Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return Session{}, databaseError("commit rewind", err)
	}
	return state, nil
}

func (s *Store) Fork(ctx context.Context, source string, expected int64, checkpointID, workDir string) (Session, error) {
	if err := checkContext(ctx); err != nil {
		return Session{}, err
	}
	if s == nil || s.db == nil || !validID(source) || !validID(checkpointID) || expected < 0 || strings.TrimSpace(workDir) == "" {
		return Session{}, invalid("store, source, checkpoint, revision, and work directory are required")
	}
	lock, err := s.lockSessionID(source)
	if err != nil {
		return Session{}, err
	}
	defer lock.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, databaseError("begin fork", err)
	}
	defer tx.Rollback()
	parent, err := readSessionTx(ctx, tx, source)
	if err != nil {
		return Session{}, err
	}
	if parent.Revision != expected {
		return Session{}, ErrConflict
	}
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT owner_token FROM sessions WHERE session_id=?`, source).Scan(&owner); err != nil {
		return Session{}, databaseError("read fork owner", err)
	}
	if owner != "" {
		return Session{}, ErrConflict
	}
	var unresolved int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM action_journal WHERE session_id=? AND has_result=0`, source).Scan(&unresolved); err != nil {
		return Session{}, databaseError("check fork actions", err)
	}
	if unresolved > 0 {
		return Session{}, ErrPending
	}
	var saved checkpointContext
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT graph,messages,context,status FROM checkpoints WHERE session_id=? AND checkpoint_id=?`, source, checkpointID).Scan(&saved.Graph, &raw, &saved.Context, &saved.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, databaseError("read fork checkpoint", err)
	}
	if err = json.Unmarshal(raw, &saved.Messages); err != nil {
		return Session{}, fmt.Errorf("decode fork messages: %w", err)
	}
	id, err := randomID()
	if err != nil {
		return Session{}, err
	}
	cp, err := randomID()
	if err != nil {
		return Session{}, err
	}
	child := Session{ID: id, CheckpointID: cp, WorkflowVersion: parent.WorkflowVersion, Status: saved.Status, WorkDir: filepath.Clean(workDir)}
	updatedAt := timestampNow()
	if _, err = tx.ExecContext(ctx, `INSERT INTO sessions(session_id,revision,checkpoint_id,workflow_version,status,work_dir,owner_token,updated_at) VALUES(?,0,?,?,?,?, '',?)`, id, cp, parent.WorkflowVersion, saved.Status, child.WorkDir, updatedAt); err != nil {
		return Session{}, databaseError("create fork session", err)
	}
	encoded, _ := json.Marshal(saved.Messages)
	if _, err = tx.ExecContext(ctx, `INSERT INTO checkpoints(session_id,checkpoint_id,revision,graph,event_seq,messages,context,status) VALUES(?,?,0,?,0,?,?,?)`, id, cp, saved.Graph, encoded, saved.Context, saved.Status); err != nil {
		return Session{}, databaseError("create fork checkpoint", err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO checkpoint_plans(session_id,checkpoint_id,workflow_version,steps,plan_response,plan_context)
		SELECT ?,?,workflow_version,steps,plan_response,plan_context FROM checkpoint_plans WHERE session_id=? AND checkpoint_id=? AND ?`, id, cp, source, checkpointID, !s.hosted || len(saved.Graph) > 0); err != nil {
		return Session{}, databaseError("copy fork checkpoint plan", err)
	}
	for _, message := range saved.Messages {
		data, _ := json.Marshal(map[string]string{"text": message})
		if err := appendEventsTx(ctx, tx, child, []Event{{Type: "message", Data: data}}); err != nil {
			return Session{}, err
		}
	}
	if len(saved.Context) > 0 && string(saved.Context) != "[]" && string(saved.Context) != "null" {
		mapped, summaries, mapErr := remapForkContext(saved.Context, len(saved.Messages))
		if mapErr != nil {
			return Session{}, mapErr
		}
		if _, err := tx.ExecContext(ctx, `UPDATE checkpoints SET context=? WHERE session_id=? AND checkpoint_id=?`, mapped, id, cp); err != nil {
			return Session{}, databaseError("remap fork checkpoint context", err)
		}
		for _, summary := range summaries {
			data, _ := json.Marshal(map[string]any{"summary_id": summary.ID, "summary": summary.Text, "sources": summary.Sources})
			if err := appendEventsTx(ctx, tx, child, []Event{{Type: "context_compressed", Data: data}}); err != nil {
				return Session{}, err
			}
		}
	}
	data, _ := json.Marshal(map[string]string{"source_session_id": source, "source_checkpoint_id": checkpointID})
	if err := appendEventsTx(ctx, tx, child, []Event{{Type: "session_forked", Data: data}}); err != nil {
		return Session{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE checkpoints SET event_seq=(SELECT COALESCE(MAX(seq),0) FROM events WHERE session_id=?) WHERE session_id=? AND checkpoint_id=?`, id, id, cp); err != nil {
		return Session{}, databaseError("set fork event boundary", err)
	}

	if err := tx.Commit(); err != nil {
		return Session{}, databaseError("commit fork", err)
	}
	return child, nil
}

func remapForkContext(raw []byte, messageCount int) ([]byte, []struct {
	ID, Text string
	Sources  []int64
}, error) {
	type entry struct {
		Text      string  `json:"text"`
		Kind      string  `json:"kind"`
		SourceSeq int64   `json:"source_seq"`
		SummaryID string  `json:"summary_id"`
		Sources   []int64 `json:"sources"`
	}
	var entries []entry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, nil, fmt.Errorf("decode fork context: %w", err)
	}
	oldSeqs, err := contextSourceSeqs(raw)
	if err != nil {
		return nil, nil, err
	}
	if len(oldSeqs) != messageCount {
		return []byte("[]"), nil, nil
	}
	newSeqByOld := make(map[int64]int64, len(oldSeqs))
	for i, old := range oldSeqs {
		newSeqByOld[old] = int64(i + 1)
	}
	summaries := []struct {
		ID, Text string
		Sources  []int64
	}{}
	for i := range entries {
		if entries[i].Kind == "user" {
			mapped, ok := newSeqByOld[entries[i].SourceSeq]
			if !ok {
				return []byte("[]"), nil, nil
			}
			entries[i].SourceSeq = mapped
		}
		if entries[i].Kind == "summary" {
			for j, old := range entries[i].Sources {
				mapped, ok := newSeqByOld[old]
				if !ok {
					return []byte("[]"), nil, nil
				}
				entries[i].Sources[j] = mapped
			}
			summaries = append(summaries, struct {
				ID, Text string
				Sources  []int64
			}{entries[i].SummaryID, entries[i].Text, append([]int64(nil), entries[i].Sources...)})
		}
	}
	encoded, err := json.Marshal(entries)
	return encoded, summaries, err
}

func readCheckpointMessagesTx(ctx context.Context, tx *sql.Tx, sessionID, checkpointID string) ([]string, []int64, int64, error) {
	var raw, contextData []byte
	var horizon int64
	if err := tx.QueryRowContext(ctx, `SELECT event_seq,messages,context FROM checkpoints WHERE session_id=? AND checkpoint_id=?`, sessionID, checkpointID).Scan(&horizon, &raw, &contextData); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, 0, ErrNotFound
		}
		return nil, nil, 0, databaseError("read checkpoint messages", err)
	}
	messages := []string{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &messages); err != nil {
			return nil, nil, 0, fmt.Errorf("decode checkpoint messages: %w", err)
		}
	}
	sources, err := contextSourceSeqs(contextData)
	if err != nil {
		return nil, nil, 0, err
	}
	if len(sources) != len(messages) {
		sources = nil
		rows, err := tx.QueryContext(ctx, `SELECT seq,data FROM events WHERE session_id=? AND seq<=? AND event_type='message' ORDER BY seq`, sessionID, horizon)
		if err != nil {
			return nil, nil, 0, databaseError("read legacy checkpoint message sources", err)
		}
		oldEvents := []messageSourceEvent{}
		for rows.Next() {
			var seq int64
			var data []byte
			if err := rows.Scan(&seq, &data); err != nil {
				rows.Close()
				return nil, nil, 0, databaseError("read legacy message source", err)
			}
			var item struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(data, &item); err != nil {
				rows.Close()
				return nil, nil, 0, fmt.Errorf("decode legacy message source: %w", err)
			}
			oldEvents = append(oldEvents, messageSourceEvent{seq, item.Text})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, nil, 0, databaseError("iterate legacy message sources", err)
		}
		if err := rows.Close(); err != nil {
			return nil, nil, 0, databaseError("close legacy message sources", err)
		}
		if mapped, ok := uniqueMessageSourceMap(messages, oldEvents); ok {
			sources = mapped
		} else {
			sources = make([]int64, len(messages))
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT seq,data FROM events WHERE session_id=? AND seq>? AND event_type='message' ORDER BY seq`, sessionID, horizon)
	if err != nil {
		return nil, nil, 0, databaseError("read messages after checkpoint", err)
	}
	defer rows.Close()
	for rows.Next() {
		var data []byte
		var seq int64
		var item struct {
			Text string `json:"text"`
		}
		if err := rows.Scan(&seq, &data); err != nil {
			return nil, nil, 0, databaseError("read message after checkpoint", err)
		}
		if err := json.Unmarshal(data, &item); err != nil {
			return nil, nil, 0, fmt.Errorf("decode message after checkpoint: %w", err)
		}
		messages = append(messages, item.Text)
		sources = append(sources, seq)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, 0, databaseError("iterate messages after checkpoint", err)
	}
	var max int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM events WHERE session_id=?`, sessionID).Scan(&max); err != nil {
		return nil, nil, 0, databaseError("read checkpoint event boundary", err)
	}
	return messages, sources, max, nil
}

func uniqueMessageSourceMap(messages []string, events []messageSourceEvent) ([]int64, bool) {
	if len(messages) == 0 {
		return []int64{}, true
	}
	positions := make([]int, len(messages))
	var solution []int
	count := 0
	var visit func(int, int)
	visit = func(messageIndex, eventIndex int) {
		if count > 1 {
			return
		}
		if messageIndex == len(messages) {
			if count == 0 {
				solution = append([]int(nil), positions...)
			}
			count++
			return
		}
		for i := eventIndex; i < len(events); i++ {
			if events[i].text == messages[messageIndex] {
				positions[messageIndex] = i
				visit(messageIndex+1, i+1)
			}
		}
	}
	visit(0, 0)
	if count != 1 {
		return nil, false
	}
	result := make([]int64, len(messages))
	for i, p := range solution {
		result[i] = events[p].seq
	}
	return result, true
}

func readCheckpointContextTx(ctx context.Context, tx *sql.Tx, sessionID, checkpointID string) ([]byte, error) {
	var data []byte
	if err := tx.QueryRowContext(ctx, `SELECT context FROM checkpoints WHERE session_id=? AND checkpoint_id=?`, sessionID, checkpointID).Scan(&data); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, databaseError("read checkpoint context", err)
	}
	return data, nil
}

func contextSourceSeqs(raw []byte) ([]int64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var entries []struct {
		Kind      string  `json:"kind"`
		SourceSeq int64   `json:"source_seq"`
		Sources   []int64 `json:"sources"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("decode checkpoint context sources: %w", err)
	}
	seen := map[int64]bool{}
	result := []int64{}
	for _, item := range entries {
		values := item.Sources
		if item.Kind == "user" {
			values = []int64{item.SourceSeq}
		}
		for _, seq := range values {
			if seq > 0 && !seen[seq] {
				seen[seq] = true
				result = append(result, seq)
			}
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result, nil
}

// CompressionInput reads a revision's graph state, message history, and any
// durable context metadata without claiming or advancing the session.
func (s *Store) CompressionInput(ctx context.Context, id string, expected int64) (CompressionSnapshot, error) {
	if err := checkContext(ctx); err != nil {
		return CompressionSnapshot{}, err
	}
	if s == nil || s.db == nil || !validID(id) || expected < 0 {
		return CompressionSnapshot{}, invalid("store, session, and revision are required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CompressionSnapshot{}, databaseError("begin compression context read", err)
	}
	defer tx.Rollback()
	state, err := readSessionTx(ctx, tx, id)
	if err != nil {
		return CompressionSnapshot{}, err
	}
	if state.Revision != expected {
		return CompressionSnapshot{}, ErrConflict
	}
	if state.Status != "ready" && state.Status != "paused" {
		return CompressionSnapshot{}, invalid("only ready or paused sessions can be compressed")
	}
	var raw []byte
	var graphData []byte
	if err := tx.QueryRowContext(ctx, `SELECT context,graph FROM checkpoints WHERE session_id=? AND checkpoint_id=?`, id, state.CheckpointID).Scan(&raw, &graphData); err != nil {
		return CompressionSnapshot{}, databaseError("read compression checkpoint", err)
	}
	messages, sources, _, err := readCheckpointMessagesTx(ctx, tx, id, state.CheckpointID)
	if err != nil {
		return CompressionSnapshot{}, err
	}
	if len(raw) == 0 || string(raw) == "[]" || string(raw) == "null" {
		if state.Status == "ready" {
			if len(messages) == 0 {
				return CompressionSnapshot{}, invalid("there are no user messages to compress")
			}
			entries := make([]struct {
				Text      string `json:"text"`
				Kind      string `json:"kind"`
				SourceSeq int64  `json:"source_seq"`
			}, len(messages))
			for i, message := range messages {
				if i >= len(sources) || sources[i] <= 0 {
					return CompressionSnapshot{}, ErrContextUnavailable
				}
				entries[i] = struct {
					Text      string `json:"text"`
					Kind      string `json:"kind"`
					SourceSeq int64  `json:"source_seq"`
				}{message, "user", sources[i]}
			}
			raw, err = json.Marshal(entries)
			if err != nil {
				return CompressionSnapshot{}, err
			}
		}
	}
	if state.Status == "paused" && len(raw) > 0 && string(raw) != "[]" && string(raw) != "null" {
		var boundary int64
		if err := tx.QueryRowContext(ctx, `SELECT event_seq FROM checkpoints WHERE session_id=? AND checkpoint_id=?`, id, state.CheckpointID).Scan(&boundary); err != nil {
			return CompressionSnapshot{}, databaseError("read compression event boundary", err)
		}
		var entries []struct {
			Text      string  `json:"text"`
			Kind      string  `json:"kind"`
			SourceSeq int64   `json:"source_seq"`
			SummaryID string  `json:"summary_id,omitempty"`
			Sources   []int64 `json:"sources,omitempty"`
		}
		if err := json.Unmarshal(raw, &entries); err != nil {
			return CompressionSnapshot{}, fmt.Errorf("decode checkpoint context: %w", err)
		}
		rows, err := tx.QueryContext(ctx, `SELECT seq,data FROM events WHERE session_id=? AND seq>? AND event_type='message' ORDER BY seq`, id, boundary)
		if err != nil {
			return CompressionSnapshot{}, databaseError("read messages after context checkpoint", err)
		}
		for rows.Next() {
			var seq int64
			var data []byte
			if err := rows.Scan(&seq, &data); err != nil {
				rows.Close()
				return CompressionSnapshot{}, databaseError("read appended context message", err)
			}
			var item struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(data, &item); err != nil {
				rows.Close()
				return CompressionSnapshot{}, fmt.Errorf("decode appended context message: %w", err)
			}
			entries = append(entries, struct {
				Text      string  `json:"text"`
				Kind      string  `json:"kind"`
				SourceSeq int64   `json:"source_seq"`
				SummaryID string  `json:"summary_id,omitempty"`
				Sources   []int64 `json:"sources,omitempty"`
			}{item.Text, "user", seq, "", nil})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return CompressionSnapshot{}, databaseError("iterate appended context messages", err)
		}
		if err := rows.Close(); err != nil {
			return CompressionSnapshot{}, databaseError("close appended context messages", err)
		}
		raw, err = json.Marshal(entries)
		if err != nil {
			return CompressionSnapshot{}, err
		}
	}
	plan, response, planContext, err := readPlanTx(ctx, tx, id, state.WorkflowVersion)
	if err != nil {
		return CompressionSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return CompressionSnapshot{}, databaseError("finish compression context read", err)
	}
	return CompressionSnapshot{Session: state, Checkpoint: graphData, Messages: messages, MessageSources: sources, Context: raw, Plan: plan, PlanResponse: response, PlanContext: planContext}, nil
}

// Compress creates a new checkpoint and revision without changing graph state
// or action results. The caller supplies the already validated compressed context.
func (s *Store) Compress(ctx context.Context, id string, expected int64, summaryID, summary string, contextData []byte) (Session, error) {
	if err := checkContext(ctx); err != nil {
		return Session{}, err
	}
	if s == nil || s.db == nil || !validID(id) || expected < 0 || strings.TrimSpace(summaryID) == "" || strings.TrimSpace(summary) == "" || !json.Valid(contextData) {
		return Session{}, invalid("store, session, revision, summary, and valid context are required")
	}
	lock, err := s.lockSessionID(id)
	if err != nil {
		return Session{}, err
	}
	defer lock.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, databaseError("begin context compression", err)
	}
	defer tx.Rollback()
	state, err := readSessionTx(ctx, tx, id)
	if err != nil {
		return Session{}, err
	}
	if state.Revision != expected {
		return Session{}, ErrConflict
	}
	if state.Status != "ready" && state.Status != "paused" {
		return Session{}, invalid("only ready or paused sessions can be compressed")
	}
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT owner_token FROM sessions WHERE session_id=?`, id).Scan(&owner); err != nil {
		return Session{}, databaseError("read compression owner", err)
	}
	if owner != "" {
		return Session{}, ErrConflict
	}
	var graphData, messagesData []byte
	var oldBoundary int64
	if err := tx.QueryRowContext(ctx, `SELECT graph,event_seq,messages FROM checkpoints WHERE session_id=? AND checkpoint_id=?`, id, state.CheckpointID).Scan(&graphData, &oldBoundary, &messagesData); err != nil {
		return Session{}, databaseError("read compression checkpoint", err)
	}
	var checkpointMessages []string
	if err := json.Unmarshal(messagesData, &checkpointMessages); err != nil {
		return Session{}, fmt.Errorf("decode checkpoint user messages: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT data FROM events WHERE session_id=? AND seq>? AND event_type='message' ORDER BY seq`, id, oldBoundary)
	if err != nil {
		return Session{}, databaseError("read appended checkpoint messages", err)
	}
	for rows.Next() {
		var raw []byte
		var item struct {
			Text string `json:"text"`
		}
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return Session{}, databaseError("read appended checkpoint message", err)
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			rows.Close()
			return Session{}, fmt.Errorf("decode appended checkpoint message: %w", err)
		}
		checkpointMessages = append(checkpointMessages, item.Text)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return Session{}, databaseError("iterate appended checkpoint messages", err)
	}
	if err := rows.Close(); err != nil {
		return Session{}, databaseError("close appended checkpoint messages", err)
	}
	messagesData, err = json.Marshal(checkpointMessages)
	if err != nil {
		return Session{}, err
	}
	var entries []struct {
		Text      string  `json:"text"`
		Kind      string  `json:"kind"`
		SourceSeq int64   `json:"source_seq"`
		SummaryID string  `json:"summary_id"`
		Sources   []int64 `json:"sources"`
	}
	if err := json.Unmarshal(contextData, &entries); err != nil {
		return Session{}, fmt.Errorf("decode compressed context: %w", err)
	}
	var declared []int64
	found := false
	for _, item := range entries {
		if item.Kind == "summary" && item.SummaryID == summaryID {
			declared = item.Sources
			found = true
			break
		}
	}
	if !found {
		return Session{}, invalid("compressed context has no matching summary entry")
	}
	var eventData []byte
	if err := tx.QueryRowContext(ctx, `SELECT seq,data FROM events WHERE session_id=? AND event_type='context_compressed' AND json_extract(data,'$.summary_id')=?`, id, summaryID).Scan(new(int64), &eventData); err == nil {
		return Session{}, invalid("summary ID already exists")
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Session{}, databaseError("check summary ID", err)
	}
	seen := map[int64]bool{}
	for _, seq := range declared {
		if seq <= 0 || seen[seq] {
			return Session{}, invalid("summary source sequence is invalid or duplicated")
		}
		seen[seq] = true
		var eventType string
		if err := tx.QueryRowContext(ctx, `SELECT event_type FROM events WHERE session_id=? AND seq=?`, id, seq).Scan(&eventType); err != nil || eventType != "message" {
			return Session{}, invalid("summary source must identify an original message event")
		}
	}
	newID, err := randomID()
	if err != nil {
		return Session{}, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE sessions SET revision=revision+1,checkpoint_id=?,updated_at=? WHERE session_id=? AND revision=? AND owner_token=''`, newID, timestampNow(), id, expected)
	if err != nil {
		return Session{}, databaseError("update compressed session pointer", err)
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return Session{}, databaseError("check compressed session pointer", err)
	}
	if changed != 1 {
		return Session{}, ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoints(session_id,checkpoint_id,revision,graph,event_seq,messages,context,status) VALUES(?,?,?,?,?,?,?,?)`, id, newID, expected+1, graphData, oldBoundary, messagesData, contextData, state.Status); err != nil {
		return Session{}, databaseError("save compressed checkpoint", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoint_plans(session_id,checkpoint_id,workflow_version,steps,plan_response,plan_context) SELECT session_id,?,workflow_version,steps,plan_response,plan_context FROM checkpoint_plans WHERE session_id=? AND checkpoint_id=?`, newID, id, state.CheckpointID); err != nil {
		return Session{}, databaseError("copy compressed checkpoint plan", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO action_journal(session_id,initial_checkpoint_id,action_key,result,has_result,retry_authorized) SELECT session_id,?,action_key,result,has_result,retry_authorized FROM action_journal WHERE session_id=? AND initial_checkpoint_id=?`, newID, id, state.CheckpointID); err != nil {
		return Session{}, databaseError("preserve compressed checkpoint actions", err)
	}
	state.Revision++
	state.CheckpointID = newID
	data, _ := json.Marshal(map[string]any{"summary_id": summaryID, "summary": summary, "sources": declared})
	if err := appendEventsTx(ctx, tx, state, []Event{{Type: "context_compressed", Data: data}}); err != nil {
		return Session{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE checkpoints SET event_seq=(SELECT COALESCE(MAX(seq),0) FROM events WHERE session_id=?) WHERE session_id=? AND checkpoint_id=?`, id, id, newID); err != nil {
		return Session{}, databaseError("set compressed checkpoint boundary", err)
	}
	if err := tx.Commit(); err != nil {
		return Session{}, databaseError("commit context compression", err)
	}
	return state, nil
}

func (s *Store) Sources(ctx context.Context, id, summaryID string) ([]MessageSource, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil || !validID(id) || strings.TrimSpace(summaryID) == "" {
		return nil, invalid("store, session, and summary ID are required")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT data FROM events WHERE session_id=? AND event_type='context_compressed' ORDER BY seq`, id)
	if err != nil {
		return nil, databaseError("read summary events", err)
	}
	defer rows.Close()
	var sourceSeqs []int64
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, databaseError("read summary event", err)
		}
		var item struct {
			ID      string  `json:"summary_id"`
			Sources []int64 `json:"sources"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, fmt.Errorf("decode summary event: %w", err)
		}
		if item.ID == summaryID {
			sourceSeqs = item.Sources
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, databaseError("iterate summary events", err)
	}
	if err := rows.Close(); err != nil {
		return nil, databaseError("close summary events", err)
	}
	if sourceSeqs == nil {
		return nil, ErrNotFound
	}
	result := make([]MessageSource, 0, len(sourceSeqs))
	for _, seq := range sourceSeqs {
		var raw []byte
		if err := s.db.QueryRowContext(ctx, `SELECT data FROM events WHERE session_id=? AND seq=? AND event_type='message'`, id, seq).Scan(&raw); err != nil {
			return nil, databaseError("read summary source", err)
		}
		var item struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, fmt.Errorf("decode summary source: %w", err)
		}
		result = append(result, MessageSource{Seq: seq, Text: item.Text})
	}
	return result, nil
}
