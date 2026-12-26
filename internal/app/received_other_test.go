//go:build !windows && !darwin

package app

import "testing"

func checkReceived(*testing.T, string) {}
