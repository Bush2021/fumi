//go:build !windows

package config

import "errors"

// Only Windows copies are portable, so elsewhere a profile's secrets stay
// as they are: with no seal, secrets.json keeps them in plain text.
var seal func([]byte) ([]byte, error)

func unseal([]byte) ([]byte, error) { return nil, errors.ErrUnsupported }
