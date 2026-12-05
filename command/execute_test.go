package command

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCommandAppliesConfiguredTimeout(t *testing.T) {
	t.Setenv("JIG_COMMAND_HELPER", "sleep")
	t.Setenv("JIG_COMMAND_DELAY_MS", "3000")
	result, err := Execute(t.Context(), commandHelperSpec(t, t.TempDir(), 50))
	if err != nil || result.ExitCode != -1 || result.Error != context.DeadlineExceeded.Error() {
		t.Fatalf("expected a known timed-out command result, got %+v, error=%v", result, err)
	}
}

func TestCommandUsesDefaultTimeoutWhenOmitted(t *testing.T) {
	t.Setenv("JIG_COMMAND_HELPER", "short-sleep")
	result, err := Execute(t.Context(), commandHelperSpec(t, t.TempDir(), 0))
	if err != nil || result.ExitCode != 0 || result.Error != "" {
		t.Fatalf("default-timeout result = %+v, error=%v", result, err)
	}
}

func TestCommandPreservesExitOutputAndStartErrors(t *testing.T) {
	t.Setenv("JIG_COMMAND_HELPER", "exit")
	t.Setenv("JIG_COMMAND_EXIT", "7")
	result, err := Execute(t.Context(), commandHelperSpec(t, t.TempDir(), 5000))
	if err != nil || result.ExitCode != 7 || result.Stdout != "helper output" || result.Error != "" {
		t.Fatalf("nonzero command result = %+v, error=%v", result, err)
	}
	workDir := t.TempDir()
	result, err = Execute(t.Context(), Spec{
		Argv: []string{filepath.Join(workDir, "missing-executable")}, WorkDir: workDir, TimeoutMS: 5000,
	})
	if err != nil || result.ExitCode != -1 || result.Error == "" {
		t.Fatalf("missing executable result = %+v, error=%v", result, err)
	}
}

func TestCommandTruncatesBothOutputStreams(t *testing.T) {
	t.Setenv("JIG_COMMAND_HELPER", "large")
	result, err := Execute(t.Context(), commandHelperSpec(t, t.TempDir(), 5000))
	if err != nil || result.ExitCode != 0 || result.Error != "" || len(result.Stdout) != OutputLimit || len(result.Stderr) != OutputLimit || !result.StdoutTruncated || !result.StderrTruncated {
		t.Fatalf("large command result = %+v, error=%v", result, err)
	}
}

func TestCommandDoesNotLaunchWhenAlreadyCanceled(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "should-not-start")
	t.Setenv("JIG_COMMAND_HELPER", "mark")
	t.Setenv("JIG_COMMAND_READY", ready)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err := Execute(ctx, commandHelperSpec(t, t.TempDir(), 5000))
	if err != nil || result.ExitCode != -1 || result.Error != context.Canceled.Error() {
		t.Fatalf("result = %+v, error=%v", result, err)
	}
	if _, err := os.Stat(ready); !os.IsNotExist(err) {
		t.Fatalf("command was launched after cancellation: %v", err)
	}
}

func TestCommandCancellationKillsDescendants(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "descendant-ran")
	ready := filepath.Join(t.TempDir(), "descendant-ready")
	release := filepath.Join(t.TempDir(), "descendant-release")
	t.Setenv("JIG_COMMAND_HELPER", "child")
	t.Setenv("JIG_COMMAND_MARKER", marker)
	t.Setenv("JIG_COMMAND_READY", ready)
	t.Setenv("JIG_COMMAND_RELEASE", release)
	t.Setenv("JIG_COMMAND_DELAY_MS", "1500")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct {
		result Result
		err    error
	}, 1)
	workDir := t.TempDir()
	go func() {
		result, err := Execute(ctx, commandHelperSpec(t, workDir, 5000))
		done <- struct {
			result Result
			err    error
		}{result: result, err: err}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("descendant did not start before cancellation")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	got := <-done
	if got.err != nil || got.result.ExitCode != -1 || got.result.Error != context.Canceled.Error() {
		t.Fatalf("result = %+v, error=%v", got.result, got.err)
	}
	if err := os.WriteFile(release, []byte("release"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("descendant survived cancellation: stat error=%v", err)
	}
}

func TestCommandCleansDescendantsAfterParentExit(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "descendant-ran")
	ready := filepath.Join(t.TempDir(), "descendant-ready")
	release := filepath.Join(t.TempDir(), "descendant-release")
	t.Setenv("JIG_COMMAND_HELPER", "orphan")
	t.Setenv("JIG_COMMAND_MARKER", marker)
	t.Setenv("JIG_COMMAND_READY", ready)
	t.Setenv("JIG_COMMAND_RELEASE", release)
	result, err := Execute(t.Context(), commandHelperSpec(t, t.TempDir(), 5000))
	if err != nil || result.ExitCode != 0 || result.Error != "" {
		t.Fatalf("parent exit result = %+v, error=%v", result, err)
	}
	if result.StdoutTruncated || result.StderrTruncated {
		t.Fatalf("cleaned descendants should not truncate output: %+v", result)
	}
	if _, err := os.Stat(ready); err != nil {
		t.Fatalf("descendant did not report ready: %v", err)
	}
	if err := os.WriteFile(release, []byte("release"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("descendant survived command cleanup: stat error=%v", err)
	}
}

func TestCommandInvalidArgvIsKnownFailure(t *testing.T) {
	result, err := Execute(t.Context(), Spec{WorkDir: t.TempDir(), TimeoutMS: 5000})
	if err != nil || result.ExitCode != -1 || result.Error == "" {
		t.Fatalf("invalid argv result = %+v, error=%v", result, err)
	}
}

func TestCommandProcessHelper(t *testing.T) {
	mode := os.Getenv("JIG_COMMAND_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "sleep":
		time.Sleep(time.Duration(mustEnvInt("JIG_COMMAND_DELAY_MS")) * time.Millisecond)
	case "short-sleep":
		time.Sleep(20 * time.Millisecond)
		os.Exit(0)
	case "exit":
		fmt.Fprint(os.Stdout, "helper output")
		os.Exit(mustEnvInt("JIG_COMMAND_EXIT"))
	case "large":
		fmt.Fprint(os.Stdout, strings.Repeat("x", OutputLimit+1))
		fmt.Fprint(os.Stderr, strings.Repeat("y", OutputLimit+1))
		os.Exit(0)
	case "child":
		child := exec.Command(os.Args[0], "-test.run=TestCommandProcessHelper")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		child.Env = append(os.Environ(), "JIG_COMMAND_HELPER=mark", "JIG_COMMAND_MARKER="+os.Getenv("JIG_COMMAND_MARKER"), "JIG_COMMAND_READY="+os.Getenv("JIG_COMMAND_READY"), "JIG_COMMAND_RELEASE="+os.Getenv("JIG_COMMAND_RELEASE"))
		if err := child.Start(); err != nil {
			os.Exit(90)
		}
		for {
			if _, err := os.Stat(os.Getenv("JIG_COMMAND_READY")); err == nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		time.Sleep(10 * time.Second)
		os.Exit(0)
	case "orphan":
		child := exec.Command(os.Args[0], "-test.run=TestCommandProcessHelper")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		child.Env = append(os.Environ(), "JIG_COMMAND_HELPER=mark", "JIG_COMMAND_MARKER="+os.Getenv("JIG_COMMAND_MARKER"), "JIG_COMMAND_READY="+os.Getenv("JIG_COMMAND_READY"), "JIG_COMMAND_RELEASE="+os.Getenv("JIG_COMMAND_RELEASE"))
		if err := child.Start(); err != nil {
			os.Exit(90)
		}
		for {
			if _, err := os.Stat(os.Getenv("JIG_COMMAND_READY")); err == nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		os.Exit(0)
	case "mark":
		_ = os.WriteFile(os.Getenv("JIG_COMMAND_READY"), []byte("ready"), 0600)
		for {
			if _, err := os.Stat(os.Getenv("JIG_COMMAND_RELEASE")); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = os.WriteFile(os.Getenv("JIG_COMMAND_MARKER"), []byte("alive"), 0600)
		os.Exit(0)
	}
	time.Sleep(10 * time.Second)
	_ = os.WriteFile(os.Getenv("JIG_COMMAND_MARKER"), []byte("alive"), 0600)
	os.Exit(0)
}

func commandHelperSpec(t *testing.T, workDir string, timeoutMS int) Spec {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Spec{Argv: []string{exe, "-test.run=^TestCommandProcessHelper$"}, WorkDir: workDir, TimeoutMS: timeoutMS}
}

func mustEnvInt(name string) int {
	value, _ := strconv.Atoi(os.Getenv(name))
	return value
}
