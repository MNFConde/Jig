//go:build !linux && !darwin

// Package local provides private local-only transport for the workflow host.
package local

import (
	"errors"
	"net"
	"net/http"
)

const (
	SocketFileName = "host.sock"
	TokenFileName  = "token"
)

var ErrUnavailable = errors.New("host local: private Unix socket unavailable on this platform")

func Listen(string, http.Handler) (net.Listener, http.Handler, error) {
	return nil, nil, ErrUnavailable
}

func ValidateDir(string) error {
	return ErrUnavailable
}

func DialTransport(string) (*http.Transport, error) {
	return nil, ErrUnavailable
}
