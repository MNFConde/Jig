package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"jig/workflow"
)

func TestUnconfirmedRunCannotReplay(t *testing.T) {
	t.Chdir(t.TempDir())
	first := attempt{Jig: "j", Node: "implement", Step: 1, Operation: "a", Run: "one"}
	f, err := reserve(first)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	first.Operation = "b"
	first.Run = "two"
	if _, err = reserve(first); !errors.Is(err, os.ErrExist) {
		t.Fatalf("replay: %v", err)
	}
	first.Step++
	next, err := reserve(first)
	if err != nil {
		t.Fatal(err)
	}
	next.Close()
}

func TestDisconnectedStreamDoesNotResubmit(t *testing.T) {
	submitted := make(chan bool, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/events":
			w.WriteHeader(200)
		case "/v1/agent":
			submitted <- true
			w.WriteHeader(202)
		default:
			w.WriteHeader(200)
		}
	}))
	defer srv.Close()
	c := client{http: &http.Client{Transport: redirectToFixture(srv.URL)}, sid: "s"}
	_, err := c.run(context.Background(), workflow.AgentInput{}, "one")
	if !errors.Is(err, io.ErrUnexpectedEOF) || len(submitted) != 1 {
		t.Fatalf("submits=%d err=%v", len(submitted), err)
	}
}

type redirectToFixture string

func (addr redirectToFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	target, _ := url.Parse(string(addr))
	clone := r.Clone(r.Context())
	clone.URL.Host = target.Host
	return http.DefaultTransport.RoundTrip(clone)
}

func TestFixtureRefusesUnexpectedWrite(t *testing.T) {
	t.Chdir(t.TempDir())
	c := client{sid: "probe"}
	in := workflow.AgentInput{Step: 1, NodeID: "implement"}
	target, _ := filepath.Abs("add.go")
	data := []byte(fmt.Sprintf(`{"session_id":"probe","tool_name":"write","action":"write","params":{"file_path":%q,"new_content":"unexpected"}}`, target))
	if err := c.fixturePermission(context.Background(), in, data); err == nil {
		t.Fatal("approved unexpected content")
	}
}
