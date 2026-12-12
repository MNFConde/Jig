package tui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"jig/core"
	"jig/session"
)

const (
	streamRetryMin = 300 * time.Millisecond
	streamRetryMax = 5 * time.Second
)

func (b *HTTPBackend) Subscribe(ctx context.Context, id string, after int64) (<-chan StreamItem, func()) {
	ctx, cancel := context.WithCancel(ctx)
	out := make(chan StreamItem, 64)
	go func() {
		defer close(out)
		cursor := after
		delay := streamRetryMin
		for ctx.Err() == nil {
			next, connectedFor := b.streamOnce(ctx, id, cursor, out)
			cursor = next
			if ctx.Err() != nil {
				return
			}
			// A server may repeatedly flush headers and close. Only a sustained
			// connection resets the delay, even if a short one delivered a frame.
			if connectedFor >= streamRetryMax {
				delay = streamRetryMin
			}
			select {
			case out <- StreamItem{Error: errors.New("stream disconnected; reconnecting from last committed event")}:
			case <-ctx.Done():
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = min(2*delay, streamRetryMax)
		}
	}()
	return out, cancel
}

func (b *HTTPBackend) streamOnce(ctx context.Context, id string, cursor int64, out chan<- StreamItem) (int64, time.Duration) {
	path := sessionPath(id) + "/events/stream?after=" + strconv.FormatInt(cursor, 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.BaseURL+path, nil)
	if err != nil {
		return cursor, 0
	}
	resp, err := b.Client.Do(req)
	if err != nil {
		return cursor, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return cursor, 0
	}
	connected := time.Now()
	select {
	case out <- StreamItem{Ready: true}:
	case <-ctx.Done():
		return cursor, 0
	}
	cursor = b.readSSE(ctx, resp.Body, cursor, out)
	return cursor, time.Since(connected)
}

func (b *HTTPBackend) readSSE(ctx context.Context, body io.Reader, cursor int64, out chan<- StreamItem) int64 {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var eventName, eventID string
	var data strings.Builder
	deliver := func() bool {
		if data.Len() == 0 {
			eventName, eventID = "", ""
			return true
		}
		payload := strings.TrimSuffix(data.String(), "\n")
		item := StreamItem{}
		switch eventName {
		case "transient":
			var frame core.OutputFrame
			if json.Unmarshal([]byte(payload), &frame) != nil {
				eventName, eventID = "", ""
				data.Reset()
				return true
			}
			item.Output = &frame
		default:
			var event session.Event
			if json.Unmarshal([]byte(payload), &event) != nil {
				eventName, eventID = "", ""
				data.Reset()
				return true
			}
			if event.Seq == 0 && eventID != "" {
				event.Seq, _ = strconv.ParseInt(eventID, 10, 64)
			}
			if event.Seq > cursor {
				cursor = event.Seq
				item.Event = &event
			}
		}
		eventName, eventID = "", ""
		data.Reset()
		if item.Output == nil && item.Event == nil {
			return true
		}
		select {
		case out <- item:
			return true
		case <-ctx.Done():
			return false
		}
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if !deliver() {
				return cursor
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, ok := strings.Cut(line, ":")
		if !ok {
			field, value = line, ""
		} else {
			value = strings.TrimPrefix(value, " ")
		}
		switch field {
		case "event":
			eventName = value
		case "id":
			eventID = value
		case "data":
			data.WriteString(value)
			data.WriteByte('\n')
		}
	}
	return cursor
}
