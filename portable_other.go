//go:build !windows

package main

// portableData returns "": a folder inside a macOS app bundle would break
// its signature, so only Windows copies are portable.
func portableData() string { return "" }
