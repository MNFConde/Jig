package model

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	"github.com/charmbracelet/crush/internal/jigwire"
	"github.com/google/uuid"
)

type jigPrompt struct {
	ID         string `json:"prompt_id"`
	Kind, Text string
}
type jigStatus struct {
	ActiveChild                                               *jigEvent `json:"active_child"`
	ID                                                        string    `json:"session_id"`
	Workflow                                                  string    `json:"workflow_version"`
	Checkpoint                                                string    `json:"checkpoint_id"`
	Status, Task, Node, Verification, Diagnostic, Observation string
	Step                                                      int
	Revision                                                  int64
	Active                                                    bool
	Steps, Operations                                         []string
	Pending                                                   []string `json:"pending_actions"`
	Prompt                                                    *jigPrompt
}
type jigEntry struct {
	Revision     int64
	ID           string `json:"session_id"`
	Task, Status string
	Pending      bool
}
type jigRequest struct {
	delivery                                *jigDelivery
	version                                 string
	op, id, arg, prompt, checkpoint, action string
	revision                                int64
	typed                                   bool
}

func word(v string) (string, string) {
	v = strings.TrimSpace(v)
	i := strings.IndexFunc(v, unicode.IsSpace)
	if i < 0 {
		return v, ""
	}
	return v[:i], strings.TrimSpace(v[i:])
}

const jigHelp = "Jig usage · /jig start <task> · /jig status|continue|resume|cancel <session> · /jig answer <session> <prompt> <answer>"

func validJigID(id string) bool { return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == "" }

func parseJig(value string) (jigRequest, bool) {
	_, line := word(value)
	op, args := word(line)
	r := jigRequest{op: op, typed: true}
	if op == "start" {
		r.arg = args
		return r, args != ""
	}
	id, tail := word(args)
	r.id = id
	if !validJigID(id) {
		return r, false
	}
	switch op {
	case "answer":
		r.prompt, r.arg = word(tail)
		return r, r.prompt != "" && r.arg != ""
	case "status", "continue", "resume", "cancel":
		return r, tail == ""
	}
	return r, false
}

func jigGet(c *jigwire.Client, id string) (jigStatus, error) {
	var s jigStatus
	if !validJigID(id) {
		return s, errors.New("invalid session")
	}
	if err := c.Do("GET", "/v1/sessions/"+id+"?workspace_id="+c.WorkspaceID, nil, &s); err != nil {
		return s, err
	}
	if s.ID != id || s.Checkpoint == "" {
		return s, errors.New("invalid status")
	}
	return s, nil
}

// Interactive writes use the checkpoint that was actually displayed.
func (r jigRequest) post(c *jigwire.Client) (string, error) {
	path := "/v1/sessions/" + r.id + "/" + r.op
	q := map[string]any{"workspace_id": c.WorkspaceID, "request_id": uuid.NewString()}
	switch r.op {
	case "start":
		path = "/v1/start"
		if r.delivery != nil && r.delivery.startID != "" {
			q["request_id"] = r.delivery.startID
		}
		q["workflow_id"], q["task"] = c.WorkflowID, r.arg
		if r.version != "" {
			q["workflow_id"], q["selected"] = r.version, true
		}
	case "answer":
		delete(q, "request_id")
		q["prompt_id"], q["answer"] = r.prompt, r.arg
	default:
		if r.typed {
			s, err := jigGet(c, r.id)
			if err != nil {
				return "", err
			}
			r.checkpoint = s.Checkpoint
		}
		q["checkpoint_id"] = r.checkpoint
		if r.action != "" {
			path = "/v1/sessions/" + r.id + "/resume"
			q["action_id"], q["revision"] = r.action, r.revision
			if r.op == "retry" {
				q["retry"] = true
			} else {
				if !json.Valid([]byte(r.arg)) || strings.TrimSpace(r.arg) == "null" {
					return "", errors.New("expected a verified JSON result")
				}
				q["result"] = json.RawMessage(r.arg)
			}
		}
	}
	var result jigStatus
	if err := c.Do("POST", path, q, &result); err != nil {
		return "", err
	}
	if !validJigID(result.ID) || (r.id != "" && result.ID != r.id) {
		return "", errors.New("invalid acknowledgement")
	}
	return result.ID, nil
}
