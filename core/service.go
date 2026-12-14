// Package core implements the workflow and session operations shared by Jig's interfaces.
package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"jig/session"
	"jig/workflow"
)

type Service struct {
	store        *session.Store
	agent        workflow.Agent
	external     bool
	hosted       *HostOptions
	outputs      *outputHub
	defaultMu    sync.RWMutex
	defaultModel *workflow.ModelConfig
}

var (
	ErrInvalidPlan     = errors.New("invalid_plan")
	ErrExecutionFailed = errors.New("execution_error")
)

func Open(ctx context.Context, path string) (*Service, error) {
	return open(ctx, path, nil)
}

// OpenWithAgent opens the core service with an injected Agent implementation.
func OpenWithAgent(ctx context.Context, path string, agent workflow.Agent) (*Service, error) {
	if agent == nil {
		agent = workflow.FixedAgent
	}
	return open(ctx, path, agent)
}

func open(ctx context.Context, path string, agent workflow.Agent) (*Service, error) {
	store, err := session.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	return &Service{store: store, agent: agent, outputs: newOutputHub()}, nil
}

func (s *Service) Close() error { return s.store.Close() }

type Publication struct {
	Version string `json:"workflow_version"`
	Status  string `json:"status"`
}

// ValidateWorkflow parses and compiles the definition without opening storage.
func ValidateWorkflow(ctx context.Context, input []byte) (Publication, error) {
	result, _, err := buildSnapshot(ctx, input)
	return result, err
}

func (s *Service) PublishWorkflow(ctx context.Context, input []byte) (Publication, error) {
	result, snapshot, err := buildSnapshot(ctx, input)
	if err != nil {
		return Publication{}, err
	}
	if err := s.store.Publish(ctx, result.Version, snapshot); err != nil {
		return Publication{}, err
	}
	result.Status = "published"
	return result, nil
}

func buildSnapshot(ctx context.Context, input []byte) (Publication, []byte, error) {
	definition, err := workflow.Parse(input)
	if err != nil {
		return Publication{}, nil, fmt.Errorf("%w: %w", session.ErrInvalid, err)
	}
	if _, err := workflow.Compile(ctx, definition); err != nil {
		return Publication{}, nil, fmt.Errorf("%w: compile workflow: %w", session.ErrInvalid, err)
	}
	snapshot, err := json.Marshal(definition)
	if err != nil {
		return Publication{}, nil, fmt.Errorf("encode workflow snapshot: %w", err)
	}
	return Publication{Version: definition.Version, Status: "validated"}, snapshot, nil
}

func (s *Service) Create(ctx context.Context, workDir string) (session.Session, error) {
	return s.create(ctx, workDir, false)
}

// CreateDemo binds the deterministic mock snapshot when the default workflow is active.
func (s *Service) CreateDemo(ctx context.Context, workDir string) (session.Session, error) {
	return s.create(ctx, workDir, true)
}

func (s *Service) create(ctx context.Context, workDir string, demo bool) (session.Session, error) {
	path, err := filepath.Abs(workDir)
	if err != nil {
		return session.Session{}, fmt.Errorf("%w: work directory: %w", session.ErrInvalid, err)
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return session.Session{}, fmt.Errorf("%w: work directory: %w", session.ErrInvalid, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return session.Session{}, fmt.Errorf("%w: work directory: %w", session.ErrInvalid, err)
	}
	if !info.IsDir() {
		return session.Session{}, fmt.Errorf("%w: work directory %q is not a directory", session.ErrInvalid, path)
	}
	base, snapshot, bound, boundSnapshot, err := s.defaultSnapshots(ctx)
	if err != nil {
		return session.Session{}, err
	}
	if demo {
		var definition workflow.Definition
		if err := json.Unmarshal(DefaultWorkflow(), &definition); err != nil {
			return session.Session{}, err
		}
		definition.Simulation = "mock-v1"
		raw, err := json.Marshal(definition)
		if err != nil {
			return session.Session{}, err
		}
		bound, boundSnapshot, err = buildSnapshot(ctx, raw)
		if err != nil {
			return session.Session{}, err
		}
	}
	return s.store.CreateWithDefault(ctx, path, base.Version, snapshot, bound.Version, boundSnapshot)
}

func (s *Service) Append(ctx context.Context, id string, expected int64, text string) (session.Session, error) {
	if strings.TrimSpace(text) == "" {
		return session.Session{}, fmt.Errorf("%w: message must not be empty", session.ErrInvalid)
	}
	return s.store.Append(ctx, id, expected, text)
}

func (s *Service) Status(ctx context.Context, id string) (session.Session, error) {
	return s.store.Status(ctx, id)
}

// RecentSessions lists recently created sessions for interactive selection.
func (s *Service) RecentSessions(ctx context.Context) ([]session.Session, error) {
	return s.store.RecentSessions(ctx)
}

// ListSessions returns a cursor-paginated view for local and remote browsers.
func (s *Service) ListSessions(ctx context.Context, limit int, cursor string) (session.SessionPage, error) {
	return s.store.ListSessions(ctx, limit, cursor)
}

// Workflow returns the immutable definition pinned to a session.
func (s *Service) Workflow(ctx context.Context, id string) (workflow.Definition, error) {
	state, err := s.store.Status(ctx, id)
	if err != nil {
		return workflow.Definition{}, err
	}
	definition, err := s.store.ReadSnapshot(ctx, state.WorkflowVersion)
	if err != nil {
		return workflow.Definition{}, err
	}
	return workflow.Parse(definition)
}

func (s *Service) Failure(ctx context.Context, id string) (session.Failure, error) {
	return s.store.Failure(ctx, id)
}
func (s *Service) Confirm(ctx context.Context, id string, revision int64, key string, result []byte) (session.Session, error) {
	return s.store.Confirm(ctx, id, revision, key, result)
}
func (s *Service) Retry(ctx context.Context, id string, revision int64, key string) (session.Session, error) {
	return s.store.Retry(ctx, id, revision, key)
}

func (s *Service) ReadEvents(ctx context.Context, id string, after int64) (session.Session, []session.Event, error) {
	state, events, _, err := s.ReadEventBatch(ctx, id, after)
	return state, events, err
}

// ReadEventBatch returns state and events from the same committed SQLite view.
func (s *Service) ReadEventBatch(ctx context.Context, id string, after int64) (session.Session, []session.Event, int64, error) {
	if after < 0 {
		return session.Session{}, nil, after, fmt.Errorf("%w: event cursor must be nonnegative", session.ErrInvalid)
	}
	return s.store.ReadEventBatch(ctx, id, after)
}

// ReadEventPage returns a finite batch of committed events and its matching state.
func (s *Service) ReadEventPage(ctx context.Context, id string, after int64, limit int) (session.Session, []session.Event, int64, error) {
	if after < 0 {
		return session.Session{}, nil, after, fmt.Errorf("%w: event cursor must be nonnegative", session.ErrInvalid)
	}
	return s.store.ReadEventPage(ctx, id, after, limit)
}

// SubscribeOutput observes in-flight text for one session. Frames are process-local and never durable.
func (s *Service) SubscribeOutput(ctx context.Context, sessionID string) (<-chan OutputFrame, func()) {
	if s.outputs == nil {
		closed := make(chan OutputFrame)
		close(closed)
		return closed, func() {}
	}
	return s.outputs.subscribe(ctx, sessionID)
}

func (s *Service) hasOutputSubscribers(sessionID string) bool {
	return s.outputs != nil && s.outputs.hasSubscribers(sessionID)
}

func (s *Service) Checkpoints(ctx context.Context, id string) ([]session.Checkpoint, error) {
	return s.store.Checkpoints(ctx, id)
}

// Rewind restores an existing checkpoint as a new revision while retaining all history.
func (s *Service) Rewind(ctx context.Context, id string, revision int64, checkpoint string) (session.Session, error) {
	return s.store.Rewind(ctx, id, revision, checkpoint)
}

// Fork creates a session from a checkpoint in a canonical independent directory.
func (s *Service) Fork(ctx context.Context, id string, revision int64, checkpoint, workDir string) (session.Session, error) {
	parent, err := s.store.Status(ctx, id)
	if err != nil {
		return session.Session{}, err
	}
	path, err := filepath.Abs(workDir)
	if err != nil {
		return session.Session{}, fmt.Errorf("%w: work directory: %w", session.ErrInvalid, err)
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return session.Session{}, fmt.Errorf("%w: work directory: %w", session.ErrInvalid, err)
	}
	info, err := directoryIdentity(path)
	if err != nil {
		return session.Session{}, fmt.Errorf("%w: work directory: %w", session.ErrInvalid, err)
	}
	if !info.IsDir() {
		return session.Session{}, fmt.Errorf("%w: work directory must be a directory", session.ErrInvalid)
	}
	parentInfo, err := directoryIdentity(parent.WorkDir)
	if err != nil {
		return session.Session{}, fmt.Errorf("%w: inspect source work directory: %w", session.ErrInvalid, err)
	}
	if !parentInfo.IsDir() {
		return session.Session{}, fmt.Errorf("%w: source work directory must be a directory", session.ErrInvalid)
	}
	if os.SameFile(info, parentInfo) {
		return session.Session{}, fmt.Errorf("%w: fork work directory must differ from source", session.ErrInvalid)
	}
	return s.store.Fork(ctx, id, revision, checkpoint, path)
}

// Stat through an open handle so SameFile has a verified identity on Windows.
func directoryIdentity(path string) (os.FileInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}

// Compress stores caller-provided summary text as the session's active context.
func (s *Service) Compress(ctx context.Context, id string, revision int64, summary string) (session.Session, string, error) {
	if strings.TrimSpace(summary) == "" {
		return session.Session{}, "", fmt.Errorf("%w: summary text is required", session.ErrInvalid)
	}
	snapshot, err := s.store.CompressionInput(ctx, id, revision)
	if err != nil {
		return session.Session{}, "", err
	}
	raw := snapshot.Context
	if snapshot.Session.Status == "paused" && (len(raw) == 0 || string(raw) == "[]" || string(raw) == "null") {
		definitionBytes, err := s.store.ReadSnapshot(ctx, snapshot.Session.WorkflowVersion)
		if err != nil {
			return session.Session{}, "", err
		}
		definition, err := workflow.Parse(definitionBytes)
		if err != nil {
			return session.Session{}, "", fmt.Errorf("read pinned workflow for context inspection: %w", err)
		}
		graph, err := workflow.Compile(ctx, definition)
		if err != nil {
			return session.Session{}, "", fmt.Errorf("compile pinned workflow for context inspection: %w", err)
		}
		plan := make([]workflow.PlanStep, len(snapshot.Plan))
		for i, item := range snapshot.Plan {
			plan[i] = workflow.PlanStep{ID: item.ID, Title: item.Title}
		}
		inspected, err := graph.InspectContext(ctx, snapshot.Checkpoint, snapshot.Messages, snapshot.MessageSources, plan, snapshot.PlanResponse, snapshot.PlanContext)
		if err != nil {
			return session.Session{}, "", fmt.Errorf("%w: %v", session.ErrContextUnavailable, err)
		}
		raw, err = json.Marshal(inspected)
		if err != nil {
			return session.Session{}, "", fmt.Errorf("encode inspected checkpoint context: %w", err)
		}
	}
	var messages []workflow.ContextMessage
	if err := json.Unmarshal(raw, &messages); err != nil {
		return session.Session{}, "", fmt.Errorf("decode checkpoint context: %w", err)
	}
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return session.Session{}, "", fmt.Errorf("generate summary ID: %w", err)
	}
	summaryID := hex.EncodeToString(idBytes[:])
	compressed, sources, err := workflow.CompressContext(messages, summaryID, summary)
	if err != nil {
		return session.Session{}, "", fmt.Errorf("%w: %v", session.ErrContextUnavailable, err)
	}
	contextData, err := json.Marshal(compressed)
	if err != nil {
		return session.Session{}, "", fmt.Errorf("encode compressed context: %w", err)
	}
	state, err := s.store.Compress(ctx, id, revision, summaryID, summary, contextData)
	if err != nil {
		return session.Session{}, "", err
	}
	_ = sources
	return state, summaryID, nil
}

// Sources resolves a saved summary to its original user messages.
func (s *Service) Sources(ctx context.Context, id, summaryID string) (session.Session, []session.MessageSource, error) {
	state, err := s.store.Status(ctx, id)
	if err != nil {
		return session.Session{}, nil, err
	}
	sources, err := s.store.Sources(ctx, id, summaryID)
	return state, sources, err
}
