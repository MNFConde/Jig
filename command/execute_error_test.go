package command

import (
	"errors"
	"testing"
)

type commandExecutionCause struct{ message string }

func (cause *commandExecutionCause) Error() string { return cause.message }

func TestUnknownOutcomeWrapPreservesDiagnosticAndCause(t *testing.T) {
	cause := &commandExecutionCause{message: "clean up command process group: permission denied"}
	got := wrapOutcomeUnknown(cause)
	if got.Error() != cause.Error() {
		t.Fatalf("wrapped error text = %q, want unchanged %q", got.Error(), cause.Error())
	}
	if !errors.Is(got, ErrOutcomeUnknown) {
		t.Fatal("wrapped error does not match ErrOutcomeUnknown")
	}
	if !errors.Is(got, cause) {
		t.Fatal("wrapped error does not match its underlying cause")
	}
	var gotCause *commandExecutionCause
	if !errors.As(got, &gotCause) || gotCause != cause {
		t.Fatalf("errors.As cause = %#v, want %#v", gotCause, cause)
	}
}
