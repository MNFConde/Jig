package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	jigtui "jig/tui"
)

const editorStartupTimeout = 10 * time.Second

type editorReadyLine struct {
	line string
	err  error
}

func startEditorSubprocess(ctx context.Context, executable, database string) (jigtui.EditorHandle, error) {
	args := make([]string, 0, 5)
	if database != "" {
		args = append(args, "--db", database)
	}
	args = append(args, "editor", "--no-browser", "--ready-url")
	command := exec.Command(executable, args...)
	command.Env = os.Environ()
	stdout, err := command.StdoutPipe()
	if err != nil {
		return jigtui.EditorHandle{}, fmt.Errorf("prepare editor startup channel: %w", err)
	}
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		return jigtui.EditorHandle{}, fmt.Errorf("start editor process: %w", err)
	}
	done := make(chan error, 1)
	go func() {
		waitErr := command.Wait()
		if waitErr != nil && strings.TrimSpace(stderr.String()) != "" {
			waitErr = fmt.Errorf("%w: %s", waitErr, strings.TrimSpace(stderr.String()))
		}
		done <- waitErr
		close(done)
	}()
	ready := make(chan editorReadyLine, 1)
	go func() {
		line, readErr := bufio.NewReader(stdout).ReadString('\n')
		ready <- editorReadyLine{line: line, err: readErr}
	}()
	timer := time.NewTimer(editorStartupTimeout)
	defer timer.Stop()
	var result editorReadyLine
	select {
	case result = <-ready:
	case <-ctx.Done():
		_ = command.Process.Kill()
		waitErr := <-done
		return jigtui.EditorHandle{}, fmt.Errorf("editor startup canceled: %v%s", ctx.Err(), editorErrorSuffix(waitErr))
	case <-timer.C:
		_ = command.Process.Kill()
		waitErr := <-done
		return jigtui.EditorHandle{}, fmt.Errorf("editor did not provide a startup address within %s%s", editorStartupTimeout, editorErrorSuffix(waitErr))
	}
	if result.err != nil {
		waitErr := <-done
		return jigtui.EditorHandle{}, fmt.Errorf("editor did not provide a startup address%s", editorErrorSuffix(waitErr))
	}
	line := strings.TrimSpace(result.line)
	if !strings.HasPrefix(line, "JIG_EDITOR_URL=") {
		_ = command.Process.Kill()
		waitErr := <-done
		return jigtui.EditorHandle{}, fmt.Errorf("editor returned an invalid startup response %q%s", line, editorErrorSuffix(waitErr))
	}
	address := strings.TrimPrefix(line, "JIG_EDITOR_URL=")
	u, parseErr := url.Parse(address)
	if parseErr != nil || u.Scheme != "http" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		_ = command.Process.Kill()
		waitErr := <-done
		return jigtui.EditorHandle{}, fmt.Errorf("editor returned an invalid loopback URL %q%s", address, editorErrorSuffix(waitErr))
	}
	host := u.Hostname()
	if !strings.EqualFold(host, "localhost") {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			_ = command.Process.Kill()
			waitErr := <-done
			return jigtui.EditorHandle{}, fmt.Errorf("editor returned a non-loopback URL %q%s", address, editorErrorSuffix(waitErr))
		}
	}
	return jigtui.EditorHandle{URL: address, Done: done}, nil
}

func editorErrorSuffix(err error) string {
	if err == nil {
		return ""
	}
	return ": " + err.Error()
}
