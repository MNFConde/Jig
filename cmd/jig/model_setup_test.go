package main

import (
	"context"

	"jig/session"
	"strings"
	"testing"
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

func TestLocalSetupWrappersPreserveSessionListing(t *testing.T) {
	for _, backend := range []any{offlineSelected{}, requireModelSelection{}} {
		if _, ok := backend.(interface {
			RecentSessions(context.Context) ([]session.Session, error)
		}); !ok {
			t.Fatalf("%T does not expose local session listing", backend)
		}
	}
}
