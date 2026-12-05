package config

import (
	"strings"
	"testing"
)

func TestResolvePrecedenceAndValidation(t *testing.T) {
	env := map[string]string{"JIG_DB": "env.db", "JIG_MODEL": "environment", "JIG_MODEL_BASE_URL": "https://example.com/v1", "JIG_API_KEY_ENV": "TOKEN", "TOKEN": "secret-value"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	c, err := Resolve(map[string]string{"model": "explicit"}, lookup, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if c.Values["model"] != (Value{"explicit", "argument"}) || c.Values["db"].Source != "JIG_DB" || c.Values["model-timeout-ms"].Value != "30000" {
		t.Fatalf("values: %+v", c.Values)
	}
	for _, tc := range []struct{ name, value string }{{"db", ""}, {"model-timeout-ms", "0"}, {"model-timeout-ms", "600001"}, {"model-base-url", "https://user:password@example.com"}, {"model-base-url", "https://example.com/v1?token=secret"}, {"model-base-url", "https://example.com/v1#secret"}, {"listen", "bad"}, {"api-key-env", "MISSING"}, {"server", "file:///tmp"}} {
		t.Run(tc.name+tc.value, func(t *testing.T) {
			_, err := Resolve(map[string]string{tc.name: tc.value}, lookup, nil, false)
			if err == nil || strings.Contains(err.Error(), "secret-value") || strings.Contains(err.Error(), "password") {
				t.Fatalf("error: %v", err)
			}
		})
	}
	if _, err := Resolve(nil, func(string) (string, bool) { return "", false }, nil, false); err == nil {
		t.Fatal("library accepted missing database")
	}
}
func TestRemoteWorkdirRemainsServerPath(t *testing.T) {
	c, err := Resolve(map[string]string{"db": "db", "workdir": `C:\server\work`}, func(string) (string, bool) { return "", false }, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if c.Values["workdir"].Value != `C:\server\work` {
		t.Fatal(c)
	}
}
