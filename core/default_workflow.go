package core

import (
	"context"
	"encoding/json"

	"jig/workflow"
)

// DefaultWorkflow returns a new copy of the built-in, read-only workflow.
func DefaultWorkflow() []byte { return []byte(defaultWorkflow) }

const defaultWorkflow = `{"schema_version":2,"start":"plan","nodes":[{"id":"plan","kind":"plan","prompt":"Plan the request and identify limitations."},{"id":"split","kind":"split","prompt":"Split the plan into concrete steps."},{"id":"work","kind":"agent","prompt":"Investigate the current step using read-only tools. Do not claim to modify files or execute commands."},{"id":"review","kind":"agent","prompt":"Review the findings and report uncertainties."},{"id":"step_end","kind":"step_end"},{"id":"finish","kind":"finish"}],"edges":[{"from":"plan","to":"split","when":"next"},{"from":"split","to":"work","when":"next"},{"from":"work","to":"review","when":"next"},{"from":"review","to":"step_end","when":"next"},{"from":"step_end","to":"work","when":"more_steps"},{"from":"step_end","to":"finish","when":"done"}]}`

// DefaultModelConfig describes the model bound to future default-workflow sessions.
type DefaultModelConfig = workflow.ModelConfig

// SetDefaultModel selects a model for future sessions using the default workflow.
// Each concurrent session creation observes one complete model configuration.
func (s *Service) SetDefaultModel(model *workflow.ModelConfig) {
	s.defaultMu.Lock()
	defer s.defaultMu.Unlock()
	if model == nil {
		s.defaultModel = nil
		return
	}
	copy := *model
	s.defaultModel = &copy
}

func (s *Service) defaultSnapshots(ctx context.Context) (Publication, []byte, Publication, []byte, error) {
	s.defaultMu.RLock()
	var model *workflow.ModelConfig
	if s.defaultModel != nil {
		copy := *s.defaultModel
		model = &copy
	}
	s.defaultMu.RUnlock()

	base, snapshot, err := buildSnapshot(ctx, DefaultWorkflow())
	if err != nil {
		return Publication{}, nil, Publication{}, nil, err
	}
	if model == nil {
		return base, snapshot, base, snapshot, nil
	}
	var def workflow.Definition
	if err := json.Unmarshal(DefaultWorkflow(), &def); err != nil {
		return Publication{}, nil, Publication{}, nil, err
	}
	def.Model = model
	raw, err := json.Marshal(def)
	if err != nil {
		return Publication{}, nil, Publication{}, nil, err
	}
	bound, boundSnapshot, err := buildSnapshot(ctx, raw)
	return base, snapshot, bound, boundSnapshot, err
}

// ActiveWorkflow reads the currently published definition.
func (s *Service) ActiveWorkflow(ctx context.Context) (workflow.Definition, error) {
	raw, err := s.store.ActiveSnapshot(ctx)
	if err != nil {
		return workflow.Definition{}, err
	}
	return workflow.Parse(raw)
}

// RestoreDefaultWorkflow explicitly publishes the built-in definition.
func (s *Service) RestoreDefaultWorkflow(ctx context.Context) (Publication, error) {
	return s.PublishWorkflow(ctx, DefaultWorkflow())
}
