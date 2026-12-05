//go:build !linux && !darwin && !windows

package command

import (
	"context"
	"fmt"
	"runtime"
)

func executeCommand(_ context.Context, _ Spec) (Result, error) {
	return Result{ExitCode: -1, Error: fmt.Sprintf("command execution is unsupported on %s", runtime.GOOS)}, nil
}
