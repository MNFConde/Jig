package core

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestLocalCredentialIsolation(t *testing.T) {
	keyring.MockInit()
	const url = "https://example.test/v1"
	const key = "sensitive-sentinel"
	temp, err := LocalCredential(url, "temp", key)
	if err != nil || strings.Contains(temp, key) || os.Getenv(temp) != "" {
		t.Fatal("unsafe temporary credential")
	}
	saved, err := LocalCredential(url, "save", key)
	if err != nil || saved == temp || strings.Contains(saved, key) {
		t.Fatal("unsafe stored credential")
	}
	for _, ref := range []string{temp, saved} {
		if value, ok := LookupCredential(url, ref); !ok || value != key {
			t.Fatal("credential unavailable")
		}
		t.Setenv(ref, "wrong")
		if _, ok := LookupCredential(url+"2", ref); ok {
			t.Fatal("endpoint substitution")
		}
	}
	if ref, err := LocalCredential(url, "load", ""); err != nil || ref != saved {
		t.Fatal("reuse failed")
	}
	if _, err := LocalCredential(url, "save", "replacement"); err != nil {
		t.Fatal(err)
	}
	if v, _ := LookupCredential(url, saved); v != "replacement" {
		t.Fatal("replacement failed")
	}
	if _, err := LocalCredential(url, "delete", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := LocalCredential(url, "load", ""); err == nil {
		t.Fatal("deleted credential resolved")
	}
	if v, _ := LookupCredential(url, temp); v != key {
		t.Fatal("temporary credential overwritten")
	}
	keyring.MockInitWithError(errors.New(key))
	defer keyring.MockInit()
	for _, mode := range []string{"save", "load", "delete", "invalid"} {
		if _, err := LocalCredential(url, mode, key); err == nil || strings.Contains(err.Error(), key) {
			t.Fatal("unsafe storage error")
		}
	}
	if _, err := LocalCredential(url, "temp", ""); err == nil {
		t.Fatal("empty secret")
	}
	if _, err := LocalCredential("file:///x", "save", key); err == nil {
		t.Fatal("invalid endpoint")
	}
}

func TestModelDiscoveryBoundaries(t *testing.T) {
	const sentinel = "private-sentinel"
	t.Setenv("TEST_DISCOVERY_KEY", sentinel)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+sentinel {
			t.Error("missing authorization")
		}
		switch r.URL.Path {
		case "/ok/models":
			w.Write([]byte(`{"data":[{"id":"model-a"},{"id":"private-sentinel"},{"id":"bad\nname"}]}`))
		case "/redirect/models":
			http.Redirect(w, r, "/ok/models", 302)
		case "/empty/models":
			w.Write([]byte("{}"))
		case "/bad/models":
			w.Write([]byte("invalid"))
		default:
			http.Error(w, sentinel, 401)
		}
	}))
	defer server.Close()
	names, err := ListModels(t.Context(), server.URL+"/ok/", "TEST_DISCOVERY_KEY")
	if err != nil || len(names) != 1 || names[0] != "model-a" {
		t.Fatal("unexpected discovery result")
	}
	for _, url := range []string{"bad", server.URL + "/redirect", server.URL + "/empty", server.URL + "/bad", server.URL} {
		if _, err := ListModels(t.Context(), url, "TEST_DISCOVERY_KEY"); err == nil || strings.Contains(err.Error(), sentinel) {
			t.Fatal("unsafe discovery failure")
		}
	}
	if _, err := ListModels(t.Context(), server.URL, "JIG_LOCAL_KEY_missing"); err == nil {
		t.Fatal("missing credential accepted")
	}
	server.Close()
	if _, err := ListModels(t.Context(), server.URL, ""); err == nil {
		t.Fatal("closed endpoint accepted")
	}
}
