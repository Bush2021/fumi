// Fumi is an email client: native, quick, for every mailbox the user reads.
package main

import (
	_ "embed"
	"flag"
	"io"
	"log"
	"os"
	"path/filepath"
	// Invitations name their time zones; Windows has no IANA database of
	// its own for time.LoadLocation.
	_ "time/tzdata"

	"github.com/Bush2021/mygo-kit/desk"
	"github.com/egoist/mygo"
	// MyGo's own strings, as the menus of text fields, in Fumi's language.
	_ "github.com/egoist/mygo/locales/zh-Hans"

	"github.com/Bush2021/fumi/internal/app"
)

// The tray's icons, plain and with the dot of unread mail, are drawn by
// tools/icons at 200%: Windows scales them down for smaller scales.
var (
	//go:embed resources/tray.png
	trayIcon []byte
	//go:embed resources/tray-unread.png
	trayUnread []byte
)

func main() {
	profile := flag.String("profile", "", "keep the accounts, their passwords, the cache and the logs in this folder")
	flag.Parse()
	mygo.App.SetName("Fumi")
	// Fumi is written in Chinese: MyGo's own controls, as the calendar's
	// month and the menus of text fields, say their words in it too.
	mygo.App.SetLanguages("zh-Hans")
	if *profile == "" {
		*profile = portableData()
	}
	if *profile != "" {
		mygo.App.SetPath(mygo.PathUserData, *profile)
		mygo.App.SetPath(mygo.PathCache, filepath.Join(*profile, "cache"))
		mygo.App.SetPath(mygo.PathLogs, filepath.Join(*profile, "logs"))
	}
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)
	if dir, err := mygo.App.Path(mygo.PathLogs); err == nil {
		startLog(dir)
	}
	a, err := app.New(*profile != "")
	if err != nil {
		log.Print(err)
		mygo.App.WhenReady(func() {
			mygo.Dialog.Error("Fumi 没能启动", err.Error())
			mygo.App.Quit()
		})
		mygo.App.Run()
		os.Exit(1)
	}
	if err := mygo.Protocol.HandleFunc("fumi", a.ServeFumi); err != nil {
		log.Fatal(err)
	}
	win := desk.NewMain(a.OpenWindow, nil)
	mygo.App.OnSecondInstance(func([]string, string) { win.Show() })
	mygo.App.OnNotificationClick(func(id string) {
		win.Show()
		a.OpenNotification(id)
	})
	mygo.App.OnQuit(a.Close)
	mygo.App.WhenReady(func() {
		a.Start()
		if err := a.AddTray(trayIcon, trayUnread, win.Show); err != nil {
			log.Printf("tray: %v", err)
		}
		// At login it starts in the tray, to tell of new mail.
		if !mygo.App.WasOpenedAtLogin() {
			win.Show()
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// startLog writes the log to fumi.log too, started afresh when it grew
// past a few megabytes.
func startLog(dir string) {
	path := filepath.Join(dir, "fumi.log")
	if fi, err := os.Stat(path); err == nil && fi.Size() > 4<<20 {
		os.Rename(path, path+".old")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	log.SetOutput(io.MultiWriter(os.Stderr, f))
}
