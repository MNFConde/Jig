package host

import (
	"context"
	"database/sql"
	"net/url"
	"time"

	"jig/core"
)

func openLedger(ctx context.Context, path string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(10000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS host_progress(session_id TEXT PRIMARY KEY,step INTEGER,node TEXT,note TEXT);
CREATE TABLE IF NOT EXISTS host_observations(run_id TEXT PRIMARY KEY,evidence TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS host_usage(run_id TEXT PRIMARY KEY,input INTEGER NOT NULL,output INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS host_requests(
 request_id TEXT PRIMARY KEY, fingerprint BLOB NOT NULL, session_id TEXT NOT NULL REFERENCES sessions(session_id));
 CREATE TABLE IF NOT EXISTS host_attempts(
 protocol INTEGER NOT NULL, workspace TEXT NOT NULL, session_id TEXT NOT NULL,
 workflow TEXT NOT NULL, checkpoint TEXT NOT NULL, action TEXT NOT NULL,
 ordinal INTEGER NOT NULL, attempt INTEGER NOT NULL, remote_workspace TEXT NOT NULL,
 remote_session TEXT UNIQUE NOT NULL, run_id TEXT PRIMARY KEY,
 UNIQUE(session_id,checkpoint,action,attempt));`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// One fresh remote session per attempt isolates both history branches and
// ambiguously completed earlier runs. A reused remote ID fails closed.
func (h *Host) record(ctx context.Context, c core.ExternalCall, target remoteRun) error {
	s := c.Session
	_, err := h.db.ExecContext(ctx, `INSERT INTO host_attempts SELECT 1,?,?,?,?,?,?,COALESCE(MAX(attempt),0)+1,?,?,?
 FROM host_attempts WHERE session_id=? AND checkpoint=? AND action=?`,
		h.id, s.ID, s.WorkflowVersion, s.CheckpointID, c.Key, c.Ordinal, target.workspace, target.session, target.run, s.ID, s.CheckpointID, c.Key)
	return err
}

// Inspecting a disconnected run is read-only. Without its terminal event
// no message can be promoted to a result, including after a host restart.
func (h *Host) inspectPending(id string) {
	s, err := h.service.Status(h.ctx, id)
	if err != nil || s.Status != "pending_confirmation" {
		return
	}
	var target remoteRun
	err = h.db.QueryRowContext(h.ctx, `SELECT a.remote_workspace,a.remote_session,a.run_id
 FROM host_attempts a JOIN action_journal j ON a.session_id=j.session_id AND a.checkpoint=j.initial_checkpoint_id AND a.action=j.action_key
 WHERE a.session_id=? AND a.checkpoint=? AND j.has_result=0 ORDER BY a.rowid DESC LIMIT 1`, id, s.CheckpointID).Scan(&target.workspace, &target.session, &target.run)
	if err != nil {
		return
	}
	ctx, stop := context.WithTimeout(h.ctx, 3*time.Second)
	defer stop()
	evidence := h.connect().Inspect(ctx, target.workspace, target.session)
	_, _ = h.db.ExecContext(h.ctx, "INSERT OR REPLACE INTO host_observations VALUES(?,?)", target.run, evidence)
}

func (h *Host) observation(ctx context.Context, id, checkpoint string) string {
	var result string
	err := h.db.QueryRowContext(ctx, `SELECT o.evidence FROM host_attempts a JOIN host_observations o USING(run_id)
 JOIN action_journal j ON a.session_id=j.session_id AND a.checkpoint=j.initial_checkpoint_id AND a.action=j.action_key
 WHERE a.session_id=? AND a.checkpoint=? AND j.has_result=0 ORDER BY a.rowid DESC LIMIT 1`, id, checkpoint).Scan(&result)
	if err != nil {
		return ""
	}
	return result
}
