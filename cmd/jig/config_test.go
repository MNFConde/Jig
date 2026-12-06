package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jig/config"
	"jig/web"
)

func TestConfigCommandAndInvalidConfigurationDoNotCreateDatabase(t *testing.T) {
	root := t.TempDir()
	db := filepath.Join(root, "db.sqlite")
	t.Setenv("JIG_DB", db)
	t.Setenv("JIG_MODEL", "env-model")
	t.Setenv("JIG_MODEL_BASE_URL", "https://example.org/v1")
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

func TestRuntimeConfigWiringKeepsServerAndClientScopesSafe(t *testing.T) {
	resolved := config.Config{Values: map[string]config.Value{
		"db":               {Value: "/srv/private/state.db", Source: "argument"},
		"workdir":          {Value: "/srv/work", Source: "JIG_WORKDIR"},
		"model":            {Value: "server-model", Source: "JIG_MODEL"},
		"model-base-url":   {Value: "https://model.example/v1", Source: "argument"},
		"model-timeout-ms": {Value: "45000", Source: "argument"},
		"api-key-env":      {Value: "JIG_MODEL_KEY", Source: "JIG_API_KEY_ENV"},
		"listen":           {Value: "127.0.0.1:8080", Source: "default"},
		"server":           {Value: "http://127.0.0.1:8080", Source: "JIG_SERVER"},
	}}
	server, err := json.Marshal(serverRuntimeConfig(resolved))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"/srv/private/state.db", `"db"`} {
		if strings.Contains(string(server), secret) {
			t.Fatalf("server runtime config exposed %q: %s", secret, server)
		}
	}
	var projected web.RuntimeConfig
	if err := json.Unmarshal(server, &projected); err != nil {
		t.Fatal(err)
	}
	if projected.Values["model"].Value != "server-model" || projected.Values["model"].Source != "JIG_MODEL" || projected.Values["api-key-env"].Value != "JIG_MODEL_KEY" {
		t.Fatalf("server projection=%+v", projected)
	}
	client := remoteClientSettings(resolved, "relative/client/path")
	if client["server"].Value != "http://127.0.0.1:8080" || client["workdir"].Value != "relative/client/path" || client["workdir"].Source != "JIG_WORKDIR" {
		t.Fatalf("remote client scope=%+v", client)
	}
	defaultClient := remoteClientSettings(resolved, "")
	if defaultClient["workdir"].Value != "" || !strings.Contains(defaultClient["workdir"].Source, "服务端默认") {
		t.Fatalf("default server workdir was presented as a client path: %+v", defaultClient)
	}
}

func TestLocalTUISettingsUsesRedactedValuesAndSources(t *testing.T) {
	resolved := config.Config{Values: map[string]config.Value{
		"db":               {Value: "/work/state.db", Source: "--db"},
		"workdir":          {Value: "/work/project", Source: "JIG_WORKDIR"},
		"model":            {Value: "local-model", Source: "JIG_MODEL"},
		"model-base-url":   {Value: "https://model.example/v1?token=private", Source: "--model-base-url"},
		"model-timeout-ms": {Value: "30000", Source: "default"},
		"api-key-env":      {Value: "JIG_MODEL_KEY", Source: "JIG_API_KEY_ENV"},
		"listen":           {Value: "127.0.0.1:8080", Source: "default"},
	}}
	settings := localTUISettings(resolved)
	if settings.Scope != "本地进程" || !settings.Supported || settings.ReadOnly {
		t.Fatalf("local settings metadata = %+v", settings)
	}
	if settings.Values["db"].Value != "/work/state.db" || settings.Values["db"].Source != "--db" || settings.Values["api-key-env"].Value != "JIG_MODEL_KEY" {
		t.Fatalf("local settings omitted effective values or source: %+v", settings.Values)
	}
	if strings.Contains(settings.Values["model-base-url"].Value, "private") || !strings.Contains(settings.Values["model-base-url"].Value, "redacted") {
		t.Fatalf("query credential was not redacted: %+v", settings.Values["model-base-url"])
	}
}

func TestDefaultWorkflowCLI(t *testing.T) {
	db := filepath.Join(t.TempDir(), "state.db")
	var out, stderr bytes.Buffer
	invoke := func(args ...string) response {
		t.Helper()
		out.Reset()
		stderr.Reset()
		arguments := append([]string{"--db", db}, args...)
		if code := run(t.Context(), arguments, &out, &stderr); code != 0 {
			t.Fatalf("%v: code=%d stderr=%s", args, code, stderr.String())
		}
		var result response
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	def := invoke("workflow", "default")
	if def.WorkflowVersion == "" || len(def.Definition) == 0 {
		t.Fatalf("default: %+v", def)
	}
	created := invoke("session", "create", "--workdir", t.TempDir())
	active := invoke("workflow", "active")
	restored := invoke("workflow", "restore-default")
	if created.WorkflowVersion != def.WorkflowVersion || active.WorkflowVersion != def.WorkflowVersion || restored.WorkflowVersion != def.WorkflowVersion {
		t.Fatalf("default=%+v created=%+v active=%+v restored=%+v", def, created, active, restored)
	}
}
