package main

import (
	"bytes"
	"context"
	"testing"
)

func TestVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"--version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("version returned %d: %s", code, stderr.String())
	}
	if got, want := stdout.String(), "jig version 0.1.0\n"; got != want {
		t.Fatalf("version = %q, want %q", got, want)
	}
}
