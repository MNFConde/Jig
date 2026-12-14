//go:build !linux && !darwin

package local

import (
	"errors"
	"net/http"
	"testing"
)

func TestUnsupportedPlatformRefusesUnixHostTransport(t *testing.T) {
	if err := ValidateDir("/private"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ValidateDir() error = %v, want ErrUnavailable", err)
	}
	if _, _, err := Listen("/private", http.NotFoundHandler()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Listen() error = %v, want ErrUnavailable", err)
	}
	if _, err := DialTransport("/private/host.sock"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("DialTransport() error = %v, want ErrUnavailable", err)
	}
}
