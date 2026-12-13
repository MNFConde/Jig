package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"jig/workflow"
)

const sample = "package sample\n\nfunc Add(a, b int) int { return a + b }\n"

func (c *client) fixturePermission(ctx context.Context, in workflow.AgentInput, data json.RawMessage) error {
	var req struct {
		Session string `json:"session_id"`
		Tool    string `json:"tool_name"`
		Action  string
		Params  struct {
			Path    string `json:"file_path"`
			Content string `json:"new_content"`
		}
	}
	if err := json.Unmarshal(data, &req); err != nil {
		return err
	}
	if req.Session != c.sid {
		return nil
	}
	target, e := filepath.Abs("add.go")
	if e != nil {
		return e
	}
	_, err := os.Lstat("add.go")
	if in.NodeID != "implement" || in.Step != 1 || req.Tool != "write" || req.Action != "write" || req.Params.Path != target || req.Params.Content != sample || !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("outside fixture approval: %q %q %q step %d", req.Tool, req.Params.Path, in.NodeID, in.Step)
	}
	action := "allow"
	if os.Getenv("JIG_PROBE_FAULT") == "deny" {
		action = "deny"
	}
	var grant struct{ Resolved bool }
	if err = c.call(ctx, "/permissions/grant", map[string]any{"permission": data, "action": action}, &grant); err != nil {
		return err
	}
	if !grant.Resolved {
		return fmt.Errorf("unresolved fixture permission")
	}
	if action == "deny" {
		fmt.Println("permission denied by fixture")
	}
	return nil
}

type attempt struct {
	Jig, Operation, Node, StepID, Workspace, Session, Run string
	Step                                                  int
}

func reserve(a attempt) (*os.File, error) {
	if err := os.MkdirAll(".runs", 0700); err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s/%s", a.Jig, a.Step, a.Node, a.Run)))
	f, err := os.OpenFile(fmt.Sprintf(".runs/%x.jsonl", key), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, fmt.Errorf("cannot reserve node, do not replay: %w", err)
	}
	if err = record(f, a); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
func record(f *os.File, v any) error {
	if err := json.NewEncoder(f).Encode(v); err != nil {
		return err
	}
	return f.Sync()
}
func crushAgent(id string) workflow.Agent {
	return func(ctx context.Context, in workflow.AgentInput) (string, error) {
		if in.NodeID == "command" {
			r := in.TestResult
			if r == nil || r.ExitCode != 0 || r.Error != "" || !strings.Contains(r.Stdout, "sample") {
				return "", fmt.Errorf("missing successful Go test result")
			}
			fmt.Printf("step %d test: %s", in.Step, r.Stdout)
		}
		marker, err := os.ReadFile(".jig-probe-fixture")
		if err != nil || strings.TrimSpace(string(marker)) != "isolated" || id == "" || in.OperationID == "" {
			return "", fmt.Errorf("expected isolated fixture and operation")
		}
		dir, err := os.Getwd()
		if err != nil {
			return "", err
		}
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		c, err := connect(ctx, dir)
		if err != nil {
			return "", err
		}
		defer c.http.CloseIdleConnections()
		a := attempt{Jig: id, Operation: in.OperationID, Node: in.NodeID, StepID: in.StepID, Workspace: c.base, Session: c.sid, Run: uuid.NewString(), Step: in.Step}
		f, err := reserve(a)
		if err != nil {
			return "", err
		}
		defer f.Close()
		done, err := c.run(ctx, in, a.Run)
		if err != nil {
			return "", fmt.Errorf("pending confirmation for %s: %w", a.Node, err)
		}
		if in.NodeID == "implement" && in.Step == 1 {
			b, e := os.ReadFile("add.go")
			if e != nil || string(b) != sample {
				return "", fmt.Errorf("unverified fixture write")
			}
		}
		if err = record(f, map[string]string{"verified_message": done.Message}); err != nil {
			return "", err
		}
		fmt.Printf("verified %s step=%d\n", in.NodeID, in.Step)
		return done.Text, nil
	}
}
