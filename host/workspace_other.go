//go:build !linux && !darwin

package host

import "os"

func identity(string) (string, error)    { return "", errBinding }
func lockState(string) (*os.File, error) { return nil, errBinding }
