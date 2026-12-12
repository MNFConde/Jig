package tui

import (
	"context"
	"errors"
	"time"

	"jig/core"
	"jig/session"
)

type localEventSource interface {
	SubscribeOutput(context.Context, string) (<-chan core.OutputFrame, func())
	ReadEventBatch(context.Context, string, int64) (session.Session, []session.Event, int64, error)
}

func subscribeLocal(ctx context.Context, source localEventSource, id string, after int64) (<-chan StreamItem, func()) {
	ctx, cancel := context.WithCancel(ctx)
	out := make(chan StreamItem, 64)
	frames, stopFrames := source.SubscribeOutput(ctx, id)
	go func() {
		defer close(out)
		defer func() {
			if stopFrames != nil {
				stopFrames()
			}
		}()
		timer := time.NewTimer(streamRetryMin)
		defer timer.Stop()
		cursor, delay := after, streamRetryMin
		disconnected := false
		for ctx.Err() == nil {
			var err error
			select {
			case <-ctx.Done():
				return
			case frame, ok := <-frames:
				if ok {
					if !sendLocal(ctx, out, StreamItem{Output: &frame}) {
						return
					}
					continue
				}
				err = errors.New("output observer disconnected; reconnecting from durable events")
			case <-timer.C:
				if disconnected {
					frames, stopFrames = source.SubscribeOutput(ctx, id)
				}
				cursor, err = pollLocal(ctx, source, id, cursor, disconnected, out)
				if err == nil {
					disconnected = false
					delay = streamRetryMin
					timer.Reset(delay)
					continue
				}
			}
			stopFrames()
			frames, stopFrames = nil, nil
			if !disconnected && !sendLocal(ctx, out, StreamItem{Error: err}) {
				return
			}
			disconnected = true
			timer.Reset(delay)
			delay = min(2*delay, streamRetryMax)
		}
	}()
	return out, cancel
}

// Subscribe before reading the recovery batch, then expose buffered frames
// only after the durable read succeeded.
func pollLocal(ctx context.Context, source localEventSource, id string, cursor int64, recovering bool, out chan<- StreamItem) (int64, error) {
	_, events, next, err := source.ReadEventBatch(ctx, id, cursor)
	if err != nil {
		return cursor, err
	}
	if recovering && !sendLocal(ctx, out, StreamItem{Ready: true}) {
		return cursor, ctx.Err()
	}
	for _, event := range events {
		if !sendLocal(ctx, out, StreamItem{Event: &event}) {
			return cursor, ctx.Err()
		}
		cursor = event.Seq
	}
	return max(cursor, next), nil
}

func sendLocal(ctx context.Context, out chan<- StreamItem, item StreamItem) bool {
	select {
	case <-ctx.Done():
		return false
	case out <- item:
		return true
	}
}
