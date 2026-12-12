package tui

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"jig/core"
	"jig/session"
)

type localStreamProbe struct {
	failures int
	frames   chan core.OutputFrame
	cursors  []int64
}

func (p *localStreamProbe) SubscribeOutput(context.Context, string) (<-chan core.OutputFrame, func()) {
	p.frames = make(chan core.OutputFrame)
	return p.frames, func() {}
}

func (p *localStreamProbe) ReadEventBatch(_ context.Context, _ string, after int64) (session.Session, []session.Event, int64, error) {
	p.cursors = append(p.cursors, after)
	if len(p.cursors) <= p.failures {
		return session.Session{}, nil, 0, errors.New("unavailable")
	}
	return session.Session{}, []session.Event{{Seq: after + 1}}, after + 1, nil
}

func TestLocalSubscriptionRecovers(t *testing.T) {
	for _, mode := range []string{"read", "overflow"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &localStreamProbe{}
				if mode == "read" {
					p.failures = 2
				}
				out, cancel := subscribeLocal(t.Context(), p, "s", 7)
				defer cancel()
				if mode == "overflow" {
					close(p.frames)
				}
				if item := nextBackendItem(t, out); item.Error == nil {
					t.Fatalf("missing interruption: %+v", item)
				}
				start := time.Now()
				item := nextBackendItem(t, out)
				if !item.Ready {
					t.Fatalf("missing recovery: %+v", item)
				}
				if mode == "read" && time.Since(start) < 900*time.Millisecond {
					t.Fatal("missing exponential backoff")
				}
				if item := nextBackendItem(t, out); item.Event == nil || item.Event.Seq != 8 {
					t.Fatalf("missing resumed event: %+v", item)
				}
				for _, cursor := range p.cursors {
					if cursor != 7 {
						t.Fatalf("cursors=%v", p.cursors)
					}
				}
				p.frames <- core.OutputFrame{Kind: "output_delta", Text: "ok"}
				if item := nextBackendItem(t, out); item.Output == nil || item.Output.Text != "ok" {
					t.Fatalf("missing output: %+v", item)
				}
				close(p.frames)
				if item := nextBackendItem(t, out); item.Error == nil {
					t.Fatal("missing repeated interruption")
				}
				cancel()
				if _, ok := <-out; ok {
					t.Fatal("pending retry survived cancellation")
				}
			})
		})
	}
}
