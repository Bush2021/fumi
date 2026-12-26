package app

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// markReceived marks a file as from the internet, as browsers do: Windows
// then warns before it runs a program, and Office opens a document in
// Protected View.
func markReceived(path string) error {
	return os.WriteFile(path+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o600)
}

// openReceived opens a marked file. Windows may warn first, and a user who
// then cancels has no error to be told of.
func openReceived(path string) error {
	file, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	err = windows.ShellExecute(0, windows.StringToUTF16Ptr("open"), file, nil, nil, windows.SW_SHOWNORMAL)
	if errors.Is(err, windows.ERROR_CANCELLED) {
		return nil
	}
	return err
}

// dragsMarked tells whether an attachment dragged out arrives marked.
//
// TEMP(egoist/mygo): Explorer marks the files of a drag that offers the
// ZoneIdentifier format, which mygo.StartFileDrag can't. Drag attachments
// out on Windows too once it can.
const dragsMarked = false
