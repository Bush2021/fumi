package app

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// checkReceived checks that a file has the mark of the internet zone.
func checkReceived(t *testing.T, path string) {
	t.Helper()
	b, err := os.ReadFile(path + ":Zone.Identifier")
	if err != nil || string(b) != "[ZoneTransfer]\r\nZoneId=3\r\n" {
		t.Errorf("zone %q, %v", b, err)
	}
}

// Windows warns before a marked program runs, and to cancel there is no
// failure.
func TestCancelMarked(t *testing.T) {
	if os.Getenv("CI") == "" {
		t.Skip("shows a dialog of the system's")
	}
	path := filepath.Join(t.TempDir(), "setup.bat")
	ran := filepath.Join(filepath.Dir(path), "ran")
	if err := writeReceived(path, []byte("@echo x> \""+ran+"\"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	user32 := windows.NewLazySystemDLL("user32.dll")
	enum, class, post := user32.NewProc("EnumWindows"), user32.NewProc("GetClassNameW"), user32.NewProc("PostMessageW")
	cancel := syscall.NewCallback(func(w, _ uintptr) uintptr {
		var process uint32
		windows.GetWindowThreadProcessId(windows.HWND(w), &process)
		if process != windows.GetCurrentProcessId() {
			return 1
		}
		var name [16]uint16
		class.Call(w, uintptr(unsafe.Pointer(&name)), uintptr(len(name)))
		if windows.UTF16ToString(name[:]) == "#32770" {
			post.Call(w, 0x0010, 0, 0) // WM_CLOSE
		}
		return 1
	})
	opened := make(chan error)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
		defer windows.CoUninitialize()
		opened <- openReceived(path)
	}()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-opened:
			if err != nil {
				t.Errorf("a cancel tells %v", err)
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("it ran without a warning")
			}
			return
		case <-tick.C:
			enum.Call(cancel, 0)
		}
	}
}
