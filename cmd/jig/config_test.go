package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jig/config"
)

func TestConfigCommandAndInvalidConfigurationDoNotCreateDatabase(t *testing.T) {
	root := t.TempDir()
	db := filepath.Join(root, "db.sqlite")
	t.Setenv("JIG_DB", db)
	t.Setenv("JIG_MODEL", "env-model")
	t.Setenv("JIG_MODEL_BASE_URL", "https://example.org/v1?token=private-query")
	t.Setenv("JIG_API_KEY_ENV", "JIG_TEST_KEY")
	t.Setenv("JIG_TEST_KEY", "private-key")
	var out, errout bytes.Buffer
	if code := run(t.Context(), []string{"--db", filepath.Join(root, "flag.db"), "config", "--model", "flag-model", "--workdir", root}, &out, &errout); code != 0 {
		t.Fatalf("code=%d stderr=%s", code, errout.String())
	}
	if strings.Contains(out.String(), "private-key") || strings.Contains(out.String(), "private-query") {
		t.Fatal("credential leaked")
	}
	var cfg config.Config
	if err := json.Unmarshal(out.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Values["model"] != (config.Value{Value: "flag-model", Source: "argument"}) || cfg.Values["workdir"].Value != root || cfg.Values["db"].Source != "argument" || cfg.Values["db"].Value != filepath.Join(root, "flag.db") {
		t.Fatalf("config=%+v", cfg)
	}
	out.Reset()
	errout.Reset()
	if code := run(t.Context(), []string{"--model-timeout-ms", "bad", "session", "create"}, &out, &errout); code == 0 {
		t.Fatal("invalid timeout accepted")
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("database created: %v", err)
	}
}
