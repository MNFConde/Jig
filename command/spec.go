// Package command runs bounded external processes without depending on Jig's
// workflow or session packages.
package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	// OutputLimit is the maximum number of bytes retained from each output stream.
	OutputLimit = 64 * 1024
	// DefaultTimeoutMS is used when Spec.TimeoutMS is zero.
	DefaultTimeoutMS = 30_000
)

var (
	// ErrInvalidSpec identifies a command specification that cannot be launched.
	ErrInvalidSpec = errors.New("invalid command specification")
	// ErrInvalidResult identifies a malformed or out-of-contract command result.
	ErrInvalidResult = errors.New("invalid command result")
	// ErrOutcomeUnknown means process observation, waiting, or cleanup failed, so
	// callers must leave the action unresolved until it is explicitly recovered.
	ErrOutcomeUnknown = errors.New("command outcome is unknown")
)

// Spec describes one direct process launch. Put a shell executable and its
// arguments in Argv when shell interpretation is required. An empty WorkDir
// follows os/exec semantics and uses the caller's current directory.
type Spec struct {
	Argv      []string
	WorkDir   string
	Env       []string // nil inherits the process environment.
	TimeoutMS int
}

// Result is the bounded output and status returned by one command execution.
// Its JSON fields match Jig's persisted CommandResult contract.
type Result struct {
	ExitCode        int    `json:"exit_code"`
	Stdout          string `json:"stdout"`
	Stderr          string `json:"stderr"`
	StdoutTruncated bool   `json:"stdout_truncated"`
	StderrTruncated bool   `json:"stderr_truncated"`
	Error           string `json:"error,omitempty"`
}

// ValidateSpec reports whether a spec has a usable executable and timeout.
// A zero timeout selects DefaultTimeoutMS.
func ValidateSpec(spec Spec) error {
	if len(spec.Argv) == 0 || strings.TrimSpace(spec.Argv[0]) == "" {
		return fmt.Errorf("%w: argv must include a non-empty executable", ErrInvalidSpec)
	}
	if spec.TimeoutMS < 0 {
		return fmt.Errorf("%w: timeout_ms cannot be negative", ErrInvalidSpec)
	}
	return nil
}

// ValidateResult checks the value constraints accepted by Jig's command result
// confirmation contract. It intentionally does not require Error for exit -1
// or forbid Error for other exit codes because older stored results allowed
// both shapes.
func ValidateResult(result Result) error {
	if result.ExitCode < -1 || result.ExitCode > 255 {
		return fmt.Errorf("%w: exit_code must be between -1 and 255", ErrInvalidResult)
	}
	if len(result.Stdout) > OutputLimit || len(result.Stderr) > OutputLimit {
		return fmt.Errorf("%w: stdout and stderr are limited to %d bytes each", ErrInvalidResult, OutputLimit)
	}
	return nil
}

// DecodeResultJSON decodes and validates a confirmation result. It preserves
// the historic contract: five result fields are required, Error is optional,
// unknown fields are rejected, and legacy field combinations remain accepted.
func DecodeResultJSON(raw []byte) (Result, error) {
	var fields map[string]json.RawMessage
	if !json.Valid(raw) || json.Unmarshal(raw, &fields) != nil {
		return Result{}, fmt.Errorf("%w: JSON must be one object", ErrInvalidResult)
	}
	for _, name := range []string{"exit_code", "stdout", "stderr", "stdout_truncated", "stderr_truncated"} {
		value, ok := fields[name]
		if !ok || bytes.Equal(value, []byte("null")) {
			return Result{}, fmt.Errorf("%w: required field %q is missing or null", ErrInvalidResult, name)
		}
	}
	if len(fields) > 6 {
		return Result{}, fmt.Errorf("%w: too many fields", ErrInvalidResult)
	}
	var result Result
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrInvalidResult, err)
	}
	if err := ValidateResult(result); err != nil {
		return Result{}, err
	}
	return result, nil
}
