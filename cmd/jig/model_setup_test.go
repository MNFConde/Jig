package main

import (
	"context"
	"strings"
	"testing"

	"jig/session"
	"jig/workflow"
)

func TestModelSetupValidatesCredentialAndCorrection(t *testing.T) {
	fields := map[string]string{"model": "example", "model-base-url": "https://example.com/v1", "api-key-env": "JIG_SETUP_TEST_CREDENTIAL"}
	t.Setenv("JIG_SETUP_TEST_CREDENTIAL", "")
	_, err := validateSetupModel(fields)
	if err == nil || !strings.Contains(err.Error(), "credential") {
		t.Fatalf("missing credential: %v", err)
	}
	t.Setenv("JIG_SETUP_TEST_CREDENTIAL", "private-value")
	model, err := validateSetupModel(fields)
	if err != nil {
		t.Fatal(err)
	}
	if model.APIKeyEnv != "JIG_SETUP_TEST_CREDENTIAL" || strings.Contains(model.BaseURL, "private-value") || model.TimeoutMS != 30000 {
		t.Fatalf("incorrect model: %#v", model)
	}
	fields["model-base-url"] = "https://user:secret@example.com/v1"
	if _, err := validateSetupModel(fields); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unsafe address diagnostic: %v", err)
	}
}

func TestRuntimeModelSettingReusesConfigValidationWithoutLeakingCredential(t *testing.T) {
	t.Setenv("JIG_RUNTIME_MODEL_KEY", "private-value")
	model, err := validateRuntimeModelSetting(&workflow.ModelConfig{
		Model: "runtime-model", BaseURL: "https://example.com/v1", APIKeyEnv: "JIG_RUNTIME_MODEL_KEY", TimeoutMS: 45000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if model.APIKeyEnv != "JIG_RUNTIME_MODEL_KEY" || model.TimeoutMS != 45000 || strings.Contains(model.BaseURL, "private-value") {
		t.Fatalf("validated model=%+v", model)
	}
	if _, err := validateRuntimeModelSetting(&workflow.ModelConfig{
		Model: "runtime-model", BaseURL: "https://example.com/v1", APIKeyEnv: "JIG_RUNTIME_MODEL_MISSING", TimeoutMS: 30000,
	}); err == nil || strings.Contains(err.Error(), "private-value") {
		t.Fatalf("missing credential diagnostic=%v", err)
	}
}

func TestLocalSetupWrappersPreserveSessionListing(t *testing.T) {
	for _, backend := range []any{offlineSelected{}, requireModelSelection{}} {
		if _, ok := backend.(interface {
			RecentSessions(context.Context) ([]session.Session, error)
		}); !ok {
			t.Fatalf("%T does not expose local session listing", backend)
		}
	}
}
