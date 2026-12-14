package host

import (
	"context"
	"time"
)

type usageSource interface {
	Usage(context.Context, string, string) (int64, int64, bool)
}

func (h *Host) collect(client remote, t remoteRun) {
	c, ok := client.(usageSource)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(h.ctx, 3*time.Second)
	defer cancel()
	input, output, ok := c.Usage(ctx, t.workspace, t.session)
	if ok && input > 0 && output > 0 {
		_, _ = h.db.ExecContext(ctx, "INSERT OR IGNORE INTO host_usage VALUES(?,?,?)", t.run, input, output)
	}
}

type usage struct {
	Input   int64 `json:"input_tokens"`
	Output  int64 `json:"output_tokens"`
	Unknown int64 `json:"unknown_attempts"`
}

func (h *Host) usage(ctx context.Context, id string) *usage {
	var u usage
	err := h.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(input),0),COALESCE(SUM(output),0),COUNT(*)-COUNT(input)
 FROM host_attempts LEFT JOIN host_usage USING(run_id) WHERE session_id=?`, id).Scan(&u.Input, &u.Output, &u.Unknown)
	if err != nil {
		return nil
	}
	return &u
}
