// Fumicom is fumi.com, the console companion of Fumi.exe, as devenv.com is
// Visual Studio's. Fumi.exe is a program of the GUI subsystem, which cmd
// and PowerShell start without waiting for it: its commands would end
// after the prompt came back, with no exit code. Beside Fumi.exe, and
// first by PATHEXT, fumi.com runs a command of Fumi.exe with the same
// streams, waits for it and ends with its exit code; without a command it
// starts the app and ends.
//
// Build it for the console subsystem, beside Fumi.exe:
//
//	go build -o build/windows-amd64/fumi.com ./cmd/fumicom
package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func main() {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		fail(err)
	}
	fumi := filepath.Join(filepath.Dir(exe), "Fumi.exe")
	argv := append([]string{fumi}, os.Args[1:]...)
	if !command(os.Args[1:]) {
		// The app, with no streams, as Explorer starts it.
		_, h, err := syscall.StartProcess(fumi, argv, &syscall.ProcAttr{Env: os.Environ(), Files: []uintptr{0, 0, 0}})
		if err != nil {
			fail(err)
		}
		syscall.CloseHandle(syscall.Handle(h))
		return
	}
	// Whatever ends fumi.com, Ctrl+C, closing the console or a kill, ends
	// the command with it: Fumi.exe starts in fumi.com's job, which ends
	// its processes as fumi.com ends.
	if err := killOnClose(); err != nil {
		fail(err)
	}
	p, err := os.StartProcess(fumi, argv, &os.ProcAttr{Files: []*os.File{stream(os.Stdin, false), stream(os.Stdout, true), stream(os.Stderr, true)}})
	if err != nil {
		fail(err)
	}
	state, err := p.Wait()
	if err != nil {
		fail(err)
	}
	os.Exit(state.ExitCode())
}

// command tells arguments that run a command of Fumi.exe from those that
// start the app, which are -profile alone, as main.go reads them with the
// flag package. Another flag, a mistake or -help, is a command too, which
// Fumi.exe answers on the console.
func command(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return i+1 < len(args)
		}
		if len(a) < 2 || a[0] != '-' {
			return true
		}
		name := strings.TrimPrefix(a[1:], "-")
		if name == "profile" {
			i++ // its value
			if i == len(args) {
				return true
			}
			continue
		}
		if !strings.HasPrefix(name, "profile=") {
			return true
		}
	}
	return false
}

// stream is a standard stream to hand on. Git Bash gives a handle that is
// no stream for stderr, which could not be handed on: an output goes to
// the console in its place, as in Fumi.exe, and an input reads nothing.
func stream(f *os.File, out bool) *os.File {
	if t, err := windows.GetFileType(windows.Handle(f.Fd())); err == nil && t != windows.FILE_TYPE_UNKNOWN {
		return f
	}
	if out {
		if c, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
			return c
		}
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		fail(err)
	}
	return null
}

// killOnClose puts fumi.com in a job that ends its processes when its
// last handle closes, which is when fumi.com ends; the processes it starts
// are born in it. The handle stays open for that.
func killOnClose() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return err
	}
	return windows.AssignProcessToJobObject(job, windows.CurrentProcess())
}

func fail(err error) {
	os.Stderr.WriteString("fumi: cannot start Fumi.exe: " + err.Error() + "\n")
	os.Exit(1)
}
