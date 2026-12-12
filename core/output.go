package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"

	"jig/workflow"
)

// OutputFrame carries a transient text fragment or the end of its operation.
// It is deliberately separate from the durable session event sequence.
type OutputFrame struct {
	Kind         string `json:"kind"`
	OperationID  string `json:"operation_id"`
	BaseRevision *int64 `json:"base_revision,omitempty"`
	NodeID       string `json:"node_id"`
	Step         int    `json:"step"`
	Text         string `json:"text"`
}

type outputHub struct {
	mu          sync.RWMutex
	subscribers map[string]map[*outputSubscription]struct{}
}

const outputQueueCapacity = 64

type outputSubscription struct {
	sessionID string
	hub       *outputHub
	ctx       context.Context
	cancelCtx context.CancelFunc
	out       chan OutputFrame
	notify    chan struct{}
	done      chan struct{}
	once      sync.Once
	stopFn    func()
	mu        sync.Mutex
	queue     []OutputFrame
}

func newOutputHub() *outputHub {
	return &outputHub{subscribers: make(map[string]map[*outputSubscription]struct{})}
}

func (h *outputHub) subscribe(ctx context.Context, sessionID string) (<-chan OutputFrame, func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	subCtx, cancelCtx := context.WithCancel(ctx)
	sub := &outputSubscription{
		sessionID: sessionID, hub: h, ctx: subCtx, cancelCtx: cancelCtx,
		out: make(chan OutputFrame), notify: make(chan struct{}, 1), done: make(chan struct{}),
	}
	stop := func() {
		sub.once.Do(func() {
			h.remove(sub)
			cancelCtx()
		})
	}
	sub.stopFn = stop
	h.mu.Lock()
	if h.subscribers[sessionID] == nil {
		h.subscribers[sessionID] = make(map[*outputSubscription]struct{})
	}
	h.subscribers[sessionID][sub] = struct{}{}
	h.mu.Unlock()
	go sub.run()
	return sub.out, stop
}

func (h *outputHub) remove(sub *outputSubscription) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subscribers[sub.sessionID], sub)
	if len(h.subscribers[sub.sessionID]) == 0 {
		delete(h.subscribers, sub.sessionID)
	}
}

func (h *outputHub) publish(sessionID string, frame OutputFrame) {
	h.mu.RLock()
	subscribers := make([]*outputSubscription, 0, len(h.subscribers[sessionID]))
	for sub := range h.subscribers[sessionID] {
		subscribers = append(subscribers, sub)
	}
	h.mu.RUnlock()
	for _, sub := range subscribers {
		if sub.ctx.Err() != nil {
			continue
		}
		sub.mu.Lock()
		full := len(sub.queue) >= outputQueueCapacity
		if !full {
			sub.queue = append(sub.queue, frame)
		}
		sub.mu.Unlock()
		if full {
			// A slow observer is disconnected instead of slowing down model execution.
			sub.stopFn()
			continue
		}
		select {
		case sub.notify <- struct{}{}:
		default:
		}
	}
}

func (h *outputHub) hasSubscribers(sessionID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subscribers[sessionID]) > 0
}

func (sub *outputSubscription) run() {
	defer close(sub.out)
	for {
		select {
		case <-sub.ctx.Done():
			sub.hub.remove(sub)
			sub.clearQueue()
			return
		case <-sub.notify:
		}
		for {
			sub.mu.Lock()
			if len(sub.queue) == 0 {
				sub.mu.Unlock()
				break
			}
			frame := sub.queue[0]
			sub.queue[0] = OutputFrame{}
			sub.queue = sub.queue[1:]
			sub.mu.Unlock()
			select {
			case sub.out <- frame:
			case <-sub.ctx.Done():
				sub.hub.remove(sub)
				sub.clearQueue()
				return
			}
		}
	}
}

func (sub *outputSubscription) clearQueue() {
	sub.mu.Lock()
	for i := range sub.queue {
		sub.queue[i] = OutputFrame{}
	}
	sub.queue = nil
	sub.mu.Unlock()
}

func newOperationID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

// operation serializes the last fragment with completion. An agent may still
// hold the callback when its context is canceled.
func (h *outputHub) operation(id, operationID string, revision int64) (func(workflow.OutputDelta), func()) {
	var mu sync.Mutex
	var emitted, closed bool
	emit := func(delta workflow.OutputDelta) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		emitted = true
		h.publish(id, OutputFrame{
			Kind: "output_delta", OperationID: operationID, BaseRevision: new(revision),
			NodeID: delta.NodeID, Step: delta.Step, Text: delta.Text,
		})
	}
	finish := func() {
		mu.Lock()
		defer mu.Unlock()
		if emitted && !closed {
			h.publish(id, OutputFrame{Kind: "output_end", OperationID: operationID, BaseRevision: new(revision)})
		}
		closed = true
	}
	return emit, finish
}
