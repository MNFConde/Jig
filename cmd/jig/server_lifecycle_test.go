package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCLIServerLifecycle(t *testing.T) {
	for _, kind := range []string{"serve", "editor"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("editor ready"), 0600); err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := listener.Addr().String()
			listener.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			args := []string{"--db", filepath.Join(dir, "state.db"), kind, "--listen", addr}
			path := "/healthz"
			if kind == "editor" {
				args = append(args, "--assets", dir, "--no-browser")
				path = "/"
			}
			done := make(chan int, 1)
			go func() { var out, errout bytes.Buffer; done <- run(ctx, args, &out, &errout) }()
			deadline := time.Now().Add(5 * time.Second)
			for {
				resp, err := http.Get("http://" + addr + path)
				if err == nil {
					resp.Body.Close()
					if resp.StatusCode != http.StatusOK {
						t.Fatalf("HTTP status: %s", resp.Status)
					}
					break
				}
				select {
				case code := <-done:
					t.Fatalf("%s exited before listening: %d", kind, code)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal(fmt.Errorf("%s failed to listen: %w", kind, err))
				}
				time.Sleep(20 * time.Millisecond)
			}
			cancel()
			select {
			case code := <-done:
				if code != 0 {
					t.Fatalf("exit %d", code)
				}
			case <-time.After(6 * time.Second):
				t.Fatal("shutdown timed out")
			}
			if c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
				c.Close()
				t.Fatal("listener remained open")
			}
		})
	}
}

func TestEditorShutdownDoesNotStopAgentService(t *testing.T) {
	dir := t.TempDir()
	assets := filepath.Join(dir, "assets")
	if err := os.Mkdir(assets, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "index.html"), []byte("editor ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	reserveAddress := func() string {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
		return address
	}
	database := filepath.Join(dir, "state.db")
	agentAddress, editorAddress := reserveAddress(), reserveAddress()
	agentCtx, cancelAgent := context.WithCancel(t.Context())
	defer cancelAgent()
	editorCtx, cancelEditor := context.WithCancel(t.Context())
	defer cancelEditor()
	agentDone := make(chan int, 1)
	editorDone := make(chan int, 1)
	go func() {
		agentDone <- run(agentCtx, []string{"--db", database, "serve", "--listen", agentAddress}, io.Discard, io.Discard)
	}()
	waitForHTTP := func(url string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			response, err := http.Get(url)
			if err == nil {
				response.Body.Close()
				if response.StatusCode != http.StatusOK {
					t.Fatalf("GET %s status: %s", url, response.Status)
				}
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("server did not listen at %s", url)
	}
	waitForHTTP("http://" + agentAddress + "/healthz")
	go func() {
		editorDone <- run(editorCtx, []string{"--db", database, "editor", "--listen", editorAddress, "--assets", assets, "--no-browser"}, io.Discard, io.Discard)
	}()
	waitForHTTP("http://" + editorAddress + "/")
	cancelEditor()
	select {
	case code := <-editorDone:
		if code != 0 {
			t.Fatalf("editor exit = %d", code)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("editor shutdown timed out")
	}
	response, err := http.Get("http://" + agentAddress + "/healthz")
	if err != nil {
		t.Fatalf("Agent service stopped with editor: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("Agent health status after editor exit: %s", response.Status)
	}
	cancelAgent()
	select {
	case code := <-agentDone:
		if code != 0 {
			t.Fatalf("Agent service exit = %d", code)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("Agent service shutdown timed out")
	}
}
