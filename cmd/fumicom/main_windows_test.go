package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestCommand(t *testing.T) {
	for args, want := range map[string]bool{
		"":                    false,
		"-profile d":          false,
		"--profile d":         false,
		"-profile=d":          false,
		"accounts":            true,
		"-profile d search x": true,
		"-profile":            true,
		"-json search":        true,
		"-help":               true,
		"-- accounts":         true,
		"--":                  false,
		"-":                   true,
		"-profile=d -h":       true,
	} {
		if got := command(strings.Fields(args)); got != want {
			t.Errorf("%q: %v", args, got)
		}
	}
}

// The test binary stands for Fumi.exe when FUMICOM_FAKE is set: it writes
// its arguments and process ID, and ends with the exit code asked for, or
// sleeps.
func TestMain(m *testing.M) {
	switch os.Getenv("FUMICOM_FAKE") {
	case "":
		os.Exit(m.Run())
	case "sleep":
		os.WriteFile(os.Getenv("FUMICOM_PID"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(time.Minute)
		os.Exit(0)
	default:
		os.Stdout.WriteString(strings.Join(os.Args[1:], "|") + "\n")
		os.Stderr.WriteString("说明\n")
		code, _ := strconv.Atoi(os.Getenv("FUMICOM_FAKE"))
		os.Exit(code)
	}
}

// fumiCom builds fumi.com beside a Fumi.exe that is the test binary.
func fumiCom(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds fumi.com")
	}
	dir := t.TempDir()
	com := filepath.Join(dir, "fumi.com")
	if out, err := exec.Command("go", "build", "-o", com, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Fumi.exe"), self, 0o700); err != nil {
		t.Fatal(err)
	}
	return com
}

func TestRun(t *testing.T) {
	com := fumiCom(t)
	cmd := exec.Command(com, "-profile", `C:\a b`, "search", "x \"y\"")
	cmd.Env = append(os.Environ(), "FUMICOM_FAKE=3")
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 3 {
		t.Fatalf("exit: %v", err)
	}
	if got := out.String(); got != "-profile|C:\\a b|search|x \"y\"\n" {
		t.Errorf("arguments %q", got)
	}
	if errs.String() != "说明\n" {
		t.Errorf("stderr %q", errs.String())
	}
}

// Ending fumi.com, as Ctrl+C or closing the console does, ends the command.
func TestKilled(t *testing.T) {
	com := fumiCom(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command(com, "accounts")
	cmd.Env = append(os.Environ(), "FUMICOM_FAKE=sleep", "FUMICOM_PID="+pidFile)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h := started(t, pidFile, cmd)
	defer windows.CloseHandle(h)
	cmd.Process.Kill()
	cmd.Wait()
	if ev, _ := windows.WaitForSingleObject(h, 5000); ev != windows.WAIT_OBJECT_0 {
		windows.TerminateProcess(h, 1)
		t.Fatal("the command outlived fumi.com")
	}
}

// Without a command, fumi.com starts the app and ends at once.
func TestApp(t *testing.T) {
	com := fumiCom(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command(com, "-profile", t.TempDir())
	cmd.Env = append(os.Environ(), "FUMICOM_FAKE=sleep", "FUMICOM_PID="+pidFile)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	h := started(t, pidFile, nil)
	defer windows.CloseHandle(h)
	defer windows.TerminateProcess(h, 0)
	if ev, _ := windows.WaitForSingleObject(h, 0); ev != uint32(windows.WAIT_TIMEOUT) {
		t.Error("the app ended with fumi.com")
	}
}

// started waits for the fake Fumi.exe to write its process ID, and opens
// the process; it kills cmd when the fake does not start.
func started(t *testing.T, pidFile string, cmd *exec.Cmd) windows.Handle {
	t.Helper()
	var pid int
	for range 200 {
		if b, err := os.ReadFile(pidFile); err == nil && len(b) > 0 {
			pid, _ = strconv.Atoi(string(b))
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pid == 0 {
		if cmd != nil {
			cmd.Process.Kill()
		}
		t.Fatal("Fumi.exe did not start")
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	return h
}
