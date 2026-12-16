package core

import (
	"context"

	"jig/session"
	"jig/workflow"
)

type externalKey struct{}

// ExternalCall identifies one logical invocation across interrupted advances.
type ExternalCall struct {
	Session session.Session
	Key     string
	Ordinal int
	Step    int
}

func ExternalCallFrom(ctx context.Context) (ExternalCall, bool) {
	call, ok := ctx.Value(externalKey{}).(ExternalCall)
	return call, ok
}

// HostOptions keeps transport and command policy outside the workflow graph.
type HostOptions struct {
	Binding string
	Agent   workflow.Agent
	Command func(context.Context, string, workflow.Node) (workflow.CommandResult, error)
}

func OpenHosted(ctx context.Context, path string, opts HostOptions) (*Service, error) {
	if opts.Agent == nil || opts.Command == nil {
		return nil, session.ErrInvalid
	}
	store, err := session.OpenHosted(ctx, path, opts.Binding)
	if err != nil {
		return nil, err
	}
	return &Service{store: store, agent: opts.Agent, external: true, hosted: &opts, outputs: newOutputHub()}, nil
}

// CreateHosted binds a workspace checked by its host to an immutable version.
func (s *Service) CreateHosted(ctx context.Context, dir, version string) (session.Session, error) {
	if s.hosted == nil {
		return session.Session{}, session.ErrInvalid
	}
	return s.store.CreateVersion(ctx, dir, version)
}
