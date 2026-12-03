package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

type runCallContextKey struct{}
type checkpointStoreContextKey struct{}

type runCall struct {
	mu                    sync.Mutex
	agent                 Agent
	execute               ExecuteCommand
	events                []Event
	callbackErr           error
	status                string
	initialMessages       []string
	initialMessageSources []int64
	contextOverride       []ContextMessage
	contextSnapshot       []ContextMessage
	inspectOnly           bool
	inspectErr            error
	hasInitialMessages    bool
	definitionVersion     string
	acceptedPlan          []PlanStep
	hasAcceptedPlan       bool
	planResponse          string
	planContext           string
	persistPlan           func(context.Context, []PlanStep, string, string) error
	operationID           string
	observeOutput         func(OutputDelta)
}

func (call *runCall) setInspectError(err error) {
	call.mu.Lock()
	defer call.mu.Unlock()
	call.inspectErr = err
}

func (call *runCall) inspectionError() error {
	call.mu.Lock()
	defer call.mu.Unlock()
	return call.inspectErr
}

func (call *runCall) saveContext(messages []ContextMessage) {
	call.mu.Lock()
	defer call.mu.Unlock()
	call.contextSnapshot = cloneContextMessages(messages)
}

func (call *runCall) contextCopy() []ContextMessage {
	call.mu.Lock()
	defer call.mu.Unlock()
	return cloneContextMessages(call.contextSnapshot)
}

func callFromContext(ctx context.Context) (*runCall, bool) {
	call, ok := ctx.Value(runCallContextKey{}).(*runCall)
	return call, ok && call != nil
}

func (call *runCall) appendEvent(eventType, nodeID string, step int, data any) error {
	encoded, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode %s event: %w", eventType, err)
	}
	call.mu.Lock()
	defer call.mu.Unlock()
	call.events = append(call.events, Event{
		Type: eventType, NodeID: nodeID, Step: step, Data: json.RawMessage(encoded),
	})
	return nil
}

func (call *runCall) eventsSnapshot() []Event {
	call.mu.Lock()
	defer call.mu.Unlock()
	events := make([]Event, len(call.events))
	for i, event := range call.events {
		event.Data = append(json.RawMessage(nil), event.Data...)
		events[i] = event
	}
	return events
}

func (call *runCall) setCallbackError(err error) {
	if err == nil {
		return
	}
	call.mu.Lock()
	if call.callbackErr == nil {
		call.callbackErr = err
	}
	call.mu.Unlock()
}

func (call *runCall) callbackError() error {
	call.mu.Lock()
	defer call.mu.Unlock()
	return call.callbackErr
}

func (call *runCall) setStatus(status string) {
	call.mu.Lock()
	call.status = status
	call.mu.Unlock()
}

func (call *runCall) resultStatus() string {
	call.mu.Lock()
	defer call.mu.Unlock()
	return call.status
}

type callCheckpointStore struct {
	mu     sync.RWMutex
	values map[string][]byte
}

func newCallCheckpointStore() *callCheckpointStore {
	return &callCheckpointStore{values: make(map[string][]byte)}
}

func (store *callCheckpointStore) get(key string) ([]byte, bool) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	value, ok := store.values[key]
	return append([]byte(nil), value...), ok
}

func (store *callCheckpointStore) set(key string, value []byte) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.values[key] = append([]byte(nil), value...)
}

type contextCheckpointStore struct{}

func (contextCheckpointStore) Get(ctx context.Context, key string) ([]byte, bool, error) {
	store, ok := ctx.Value(checkpointStoreContextKey{}).(*callCheckpointStore)
	if !ok || store == nil {
		return nil, false, errors.New("per-call checkpoint store is missing from context")
	}
	value, exists := store.get(key)
	return value, exists, nil
}

func (contextCheckpointStore) Set(ctx context.Context, key string, value []byte) error {
	store, ok := ctx.Value(checkpointStoreContextKey{}).(*callCheckpointStore)
	if !ok || store == nil {
		return errors.New("per-call checkpoint store is missing from context")
	}
	store.set(key, value)
	return nil
}
