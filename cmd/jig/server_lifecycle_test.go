package main

import (
	"bytes"
	"context"
	"fmt"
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
