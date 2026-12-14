//go:build !linux && !darwin

package jigwire

import "errors"

// Connect reports that this platform has no supported private host transport.
func Connect(string, string) (*Client, error) {
	return nil, errors.New("private host transport is unavailable on this platform")
}
