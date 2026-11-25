package main

import (
	"os"
	"path/filepath"
)

// portableDir is the folder beside fumi.exe that makes a copy portable, as
// Kettle's does: with it, the accounts, settings, drafts, outbox, cache and
// logs are kept there, and the folder can move to another machine with the
// program.
const portableDir = "data"

// portableData returns the data folder beside the executable, or "" when
// there is none.
func portableData() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return ""
	}
	dir := filepath.Join(filepath.Dir(exe), portableDir)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return ""
	}
	return dir
}
