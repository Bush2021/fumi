//go:build !windows && !darwin

package app

import "github.com/egoist/mygo"

func markReceived(string) error { return nil }

func openReceived(path string) error { return mygo.Shell.OpenPath(path) }

const dragsMarked = true
