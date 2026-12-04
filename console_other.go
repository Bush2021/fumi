//go:build !windows

package main

// attachConsole does nothing: only Windows starts a program without the
// streams of the terminal that started it.
func attachConsole() {}
