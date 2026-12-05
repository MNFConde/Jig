package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
)

// Execute launches a process and returns its known result. A non-nil error is
// reserved for ErrOutcomeUnknown: the caller cannot prove that the process and
// its managed descendants stopped. Validation failures and ordinary launch,
// timeout, or cancellation failures are represented in Result with exit_code
// -1 and return a nil error, so they can be safely recorded as known results.
func Execute(ctx context.Context, spec Spec) (Result, error) {
	if ctx == nil {
		return failedResult(fmt.Errorf("%w: context is nil", ErrInvalidSpec)), nil
	}
	if err := ValidateSpec(spec); err != nil {
		return failedResult(err), nil
	}
	if spec.TimeoutMS == 0 {
		spec.TimeoutMS = DefaultTimeoutMS
	}
	spec.Argv = append([]string(nil), spec.Argv...)
	result, err := executeCommand(ctx, spec)
	if err == nil {
		return result, nil
	}
	if result.ExitCode != -1 {
		result.ExitCode = -1
	}
	if result.Error == "" {
		result.Error = err.Error()
	}
	if errors.Is(err, ErrOutcomeUnknown) {
		return result, err
	}
	return result, wrapOutcomeUnknown(err)
}

func wrapOutcomeUnknown(cause error) error {
	if cause == nil || errors.Is(cause, ErrOutcomeUnknown) {
		return cause
	}
	return unknownOutcomeError{cause: cause}
}

type unknownOutcomeError struct {
	cause error
}

func (err unknownOutcomeError) Error() string {
	return err.cause.Error()
}

func (err unknownOutcomeError) Unwrap() []error {
	return []error{ErrOutcomeUnknown, err.cause}
}

func failedResult(err error) Result {
	return Result{ExitCode: -1, Error: err.Error()}
}

type commandOutput struct {
	buffer    bytes.Buffer
	truncated bool
}

func (o *commandOutput) Write(data []byte) (int, error) {
	keep := min(len(data), OutputLimit-o.buffer.Len())
	o.truncated = o.truncated || keep < len(data)
	_, _ = o.buffer.Write(data[:keep])
	return len(data), nil
}
