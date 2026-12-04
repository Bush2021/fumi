package main

import (
	"os"
	"sync"
	"syscall"
)

var (
	consoleDLL          = syscall.NewLazyDLL("kernel32.dll")
	procAttachConsole   = consoleDLL.NewProc("AttachConsole")
	procSetStdHandle    = consoleDLL.NewProc("SetStdHandle")
	attachParentProcess = ^uintptr(0) // ATTACH_PARENT_PROCESS, (DWORD)-1
)

// attachConsole connects the standard output and error of the process to
// the console of the program that started it, as Kettle's commands do.
// mygo build makes Fumi a program of the GUI subsystem, which has none:
// Windows gives it no console, and no streams unless the starter
// redirected them. A stream that was redirected, to a file or a pipe,
// stays so. Without a console to attach to, as when Explorer started the
// program, or in a program of the console subsystem, which has its streams
// already, nothing changes.
func attachConsole() {
	attached.Do(func() {
		procAttachConsole.Call(attachParentProcess)
		os.Stdout = std(syscall.STD_OUTPUT_HANDLE, os.Stdout)
		os.Stderr = std(syscall.STD_ERROR_HANDLE, os.Stderr)
	})
}

var attached sync.Once

// std returns the stream with the standard handle id. Attaching to the
// console gives the process its handles, but Go made its streams before:
// cur is kept only if it has the handle. Without one, the stream is the
// console device; so too with a handle that is no stream, as Git Bash
// gives for stderr. Go's runtime reads the handles to write the trace of a
// crash, so the device's becomes the process's.
func std(id int, cur *os.File) *os.File {
	h, err := syscall.GetStdHandle(id)
	if err == nil && h != 0 && h != syscall.InvalidHandle && usable(h) {
		if cur.Fd() == uintptr(h) {
			return cur
		}
		return os.NewFile(uintptr(h), "CONOUT$")
	}
	f, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		return cur
	}
	procSetStdHandle.Call(uintptr(id), f.Fd()) // the API reads the low 32 bits, a DWORD
	return f
}

// usable tells a handle of a file, a pipe or a console.
func usable(h syscall.Handle) bool {
	t, err := syscall.GetFileType(h)
	return err == nil && t != syscall.FILE_TYPE_UNKNOWN
}
