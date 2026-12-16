package host

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

	"jig/session"
)

// activeChild exists only for the duration of a real remote Run. The public
// handle cannot be used as a Crush workspace, session or operation ID.
type activeChild struct {
	ID   string `json:"child_id"`
	Step int    `json:"step"`
	Node string `json:"node"`
	Task string `json:"task"`
}

func childID(run string) string {
	digest := sha256.Sum256([]byte(run))
	return hex.EncodeToString(digest[:16])
}

// A supported phase chain visits a node once per step. The action journal
// reuses accepted results on recovery. Only the last attempt (after a
// clarification or an explicit retry) can own that accepted result.
func (h *Host) completedChild(ctx context.Context, event session.Event) (string, error) {
	var run string
	err := h.db.QueryRowContext(ctx, `SELECT a.run_id FROM host_attempts a
 JOIN action_journal j ON j.session_id=a.session_id AND j.initial_checkpoint_id=a.checkpoint AND j.action_key=a.action
 WHERE a.workspace=? AND a.session_id=? AND a.workflow=? AND a.action=? AND j.has_result=1
 ORDER BY a.attempt DESC LIMIT 1`, h.id, event.SessionID, event.WorkflowVersion, fmt.Sprintf("agent:%d:%s", event.Step, event.NodeID)).Scan(&run)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return childID(run), nil
}
