//go:build !linux && !darwin

package jigwire

import (
	"strings"
	"testing"
)

func TestConnectRejectsUnsupportedPlatform(t *testing.T) {
	if client, err := Connect("", ""); client != nil || err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("Connect() = (%v, %v), want unsupported-platform error", client, err)
	}
}
