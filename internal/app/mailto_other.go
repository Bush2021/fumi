//go:build !windows && !darwin

package app

const defaultMailSupported = false

func defaultMailNote() string { return "" }

var isDefaultMail = func() bool { return false }

var makeDefaultMail = func() error { return nil }
