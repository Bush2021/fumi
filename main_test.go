package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
)

// The commands of fumi, built as a Windows GUI program as mygo build
// makes it, write to the pipes they are started with, end with their exit
// code, and leave the app's log alone. FUMI_EXE names a Fumi built before.
func TestCommandsOverPipes(t *testing.T) {
	if testing.Short() {
		t.Skip("builds Fumi")
	}
	dir := t.TempDir()
	exe := os.Getenv("FUMI_EXE")
	if exe == "" {
		exe = filepath.Join(dir, "Fumi.exe")
		args := []string{"build", "-o", exe}
		if runtime.GOOS == "windows" {
			args = append(args, "-ldflags=-H=windowsgui")
		}
		if out, err := exec.Command("go", append(args, ".")...).CombinedOutput(); err != nil {
			t.Fatalf("build: %v\n%s", err, out)
		}
	}

	profile := filepath.Join(dir, "profile")
	accs, err := config.Load(profile)
	if err != nil {
		t.Fatal(err)
	}
	acc := accs.Add(config.Account{Email: "robin@vale.example"})
	if err := accs.Save(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(profile, "cache"), 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(profile, "cache", "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	boxes, err := st.SetMailboxes(acc.ID, []store.Mailbox{{Name: "INBOX", Role: store.RoleInbox}})
	if err == nil {
		err = st.AddMessages([]store.Message{{Account: acc.ID, Mailbox: boxes[0].ID, UID: 1, MessageID: "1@x", Date: time.Now(), Subject: "Hello through a pipe"}})
	}
	st.Close()
	if err != nil {
		t.Fatal(err)
	}

	cache := filepath.Join(profile, "cache")
	before := files(t, cache)
	run := func(args ...string) (string, string, int) {
		t.Helper()
		cmd := exec.Command(exe, args...)
		var out, errs bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errs
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			var exit *exec.ExitError
			if err != nil && !errors.As(err, &exit) {
				t.Fatalf("%q: %v", args, err)
			}
		case <-time.After(30 * time.Second):
			cmd.Process.Kill()
			t.Fatalf("%q still runs", args)
		}
		return out.String(), errs.String(), cmd.ProcessState.ExitCode()
	}
	if out, errs, code := run("-profile", profile, "search", "pipe"); !strings.Contains(out, "Hello through a pipe") || errs != "" || code != 0 {
		t.Errorf("search: %d %q %q", code, out, errs)
	}
	if out, errs, code := run("accounts", "-json", "-profile", profile); !strings.HasPrefix(out, `{"accounts":[{"id":"`+acc.ID) || errs != "" || code != 0 {
		t.Errorf("accounts: %d %q %q", code, out, errs)
	}
	// Whatever the first argument, it is a command, not the app's.
	for _, arg := range []string{"serach", "12345", "search lunch", "", "search_x", "搜索"} {
		if _, errs, code := run("-profile", profile, arg); !strings.Contains(errs, "no command") || code != 2 {
			t.Errorf("%q: %d %q", arg, code, errs)
		}
	}
	if _, errs, code := run("-json", "search", "x"); !strings.Contains(errs, "flag provided but not defined: -json") ||
		!strings.Contains(errs, "usage: fumi") || code != 2 {
		t.Errorf("a flag of a command before it: %d %q", code, errs)
	}
	if _, errs, code := run("-help"); !strings.Contains(errs, "usage: fumi") || code != 0 {
		t.Errorf("-help: %d %q", code, errs)
	}
	if _, err := os.Stat(filepath.Join(profile, "logs")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("logs: %v", err)
	}
	// SQLite's own -wal and -shm may change, as for any reader.
	after := files(t, cache)
	for name, sum := range after {
		if before[name] != sum && !strings.HasSuffix(name, "-wal") && !strings.HasSuffix(name, "-shm") {
			t.Errorf("%s changed or was made", name)
		}
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			t.Errorf("%s was removed", name)
		}
	}
}

// files hashes the files of a folder and of the folders inside it, by
// their paths there.
func files(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	m := map[string][32]byte{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		rel, _ := filepath.Rel(dir, path)
		m[rel] = sha256.Sum256(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}
