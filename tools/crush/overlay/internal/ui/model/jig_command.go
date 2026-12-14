package model

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/crush/internal/jigwire"
	"github.com/google/uuid"
)

type jigStatus struct {
	ID                                                  string `json:"session_id"`
	Workflow                                            string `json:"workflow_version"`
	Checkpoint                                          string `json:"checkpoint_id"`
	Status, Node, Verification, Diagnostic, Observation string
	Step                                                int
	Active                                              bool
	Operations                                          []string
	Pending                                             []string `json:"pending_actions"`
	Prompt                                              *struct {
		ID         string `json:"prompt_id"`
		Kind, Text string
	}
}

func (s jigStatus) render(dir string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Jig status %s\n%s · active=%t · step %d · node %q\nWorkspace %q\nWorkflow %s\nOperations %s", s.ID, s.Status, s.Active, s.Step, s.Node, dir, s.Workflow, strings.Join(s.Operations, " "))
	if p := s.Prompt; p != nil {
		hint := "<answer>"
		if p.Kind == "approval" {
			hint = "allow|deny"
		}
		fmt.Fprintf(&b, "\n%s %s\n%q\n/jig answer %s %s %s", p.Kind, p.ID, p.Text, s.ID, p.ID, hint)
	}
	if len(s.Pending) > 0 {
		fmt.Fprintf(&b, "\nPending %q %q · inspect before host confirm/retry", s.Pending, s.Observation)
	}
	if s.Diagnostic != "" {
		fmt.Fprintf(&b, "\nDiagnostic %q", s.Diagnostic)
	}
	if s.Verification != "" {
		fmt.Fprintf(&b, "\nLast check %q", s.Verification)
	}
	return b.String()
}

func word(v string) (string, string) {
	v = strings.TrimSpace(v)
	i := strings.IndexFunc(v, unicode.IsSpace)
	if i < 0 {
		return v, ""
	}
	return v[:i], strings.TrimSpace(v[i:])
}

const jigHelp = "Jig usage\n/jig start <task>\n/jig status|continue|resume|cancel <session>\n/jig answer <session> <prompt> <answer>"

func jigCommand(c *jigwire.Client, value, dir string) string {
	op, args := word(strings.TrimPrefix(value, "/jig"))
	id, tail := word(args)
	path := "/v1/sessions/" + id
	q := map[string]string{"workspace_id": c.WorkspaceID, "request_id": uuid.NewString()}
	var s jigStatus
	label := "accepted"
	if op == "start" {
		if args == "" {
			return jigHelp
		}
		path, label = "/v1/start", "started"
		q["workflow_id"], q["task"] = c.WorkflowID, args
	} else {
		if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
			return jigHelp
		}
		switch op {
		case "answer":
			prompt, a := word(tail)
			if prompt == "" || a == "" {
				return jigHelp
			}
			delete(q, "request_id")
			q["prompt_id"], q["answer"] = prompt, a
		case "status", "continue", "resume", "cancel":
			if tail != "" {
				return jigHelp
			}
			if err := c.Do("GET", path+"?workspace_id="+c.WorkspaceID, nil, &s); err != nil {
				return "Jig status failed · " + err.Error()
			}
			if s.ID != id || s.Checkpoint == "" {
				return "Jig invalid status"
			}
			if op == "status" {
				return s.render(dir)
			}
			q["checkpoint_id"] = s.Checkpoint
		default:
			return jigHelp
		}
		path += "/" + op
	}
	var result jigStatus
	if err := c.Do("POST", path, q, &result); err != nil {
		return "Jig request failed · " + err.Error() + " · check status before retry"
	}
	return "Jig " + label + " " + result.ID + "\n/jig status " + result.ID
}
