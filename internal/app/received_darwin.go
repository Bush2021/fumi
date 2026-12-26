package app

import (
	"fmt"
	"time"
	"uuid"

	"github.com/egoist/mygo"
	"golang.org/x/sys/unix"
)

// markReceived puts a file in quarantine, as browsers do: macOS then checks
// a program, and asks, before it first opens.
func markReceived(path string) error {
	// 0081 is a download the user has not approved yet.
	mark := fmt.Sprintf("0081;%x;Fumi;%s", time.Now().Unix(), uuid.New())
	return unix.Setxattr(path, "com.apple.quarantine", []byte(mark), 0)
}

func openReceived(path string) error { return mygo.Shell.OpenPath(path) }

// dragsMarked tells whether an attachment dragged out arrives marked. One
// dropped on a disk without hard links, such as an exFAT one, doesn't:
// MyGo copies it there without its attributes.
const dragsMarked = true
