// Fumi is an email client: native, quick, for every mailbox the user reads.
package main

import (
	_ "embed"
	"flag"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	// Invitations name their time zones; Windows has no IANA database of
	// its own for time.LoadLocation.
	_ "time/tzdata"

	"github.com/Bush2021/mygo-kit/desk"
	"github.com/Bush2021/mygo-kit/diag"
	kitset "github.com/Bush2021/mygo-kit/settings"
	"github.com/Bush2021/mygo-kit/update"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/protocol"

	"github.com/Bush2021/fumi/internal/app"
	"github.com/Bush2021/fumi/internal/cli"
	"github.com/Bush2021/fumi/internal/config"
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
	// The uninstaller's, when it removes the data folder too: what it
	// cannot reach by the folders it deletes.
	removeData := flag.Bool("remove-data", false, "delete the accounts' passwords and tokens from the system's store, and the mail kept in a folder the user chose")
	// What the flags print, for a mistake or -help, shows in the console
	// that started Fumi.
	flag.CommandLine.SetOutput(consoleWriter{})
	flag.Usage = func() { cli.Usage(flag.CommandLine.Output()) }
	flag.Parse()
	mygo.App.SetName("Fumi")
	if *removeData {
		dir, err := mygo.App.Path(mygo.PathUserData)
		if err == nil {
			err = config.ForgetSecrets(dir, app.SystemSecrets{SecretsModule: mygo.Secrets})
		}
		if err == nil {
			err = app.RemoveMovedCache(dir)
		}
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	if *profile == "" {
		*profile = portableData()
	}
	// Fumi takes no arguments but commands, which read the mail for a
	// script or an assistant and end, beside a running Fumi or without
	// one: they take neither the lock nor the log, which are the app's.
	if flag.NArg() > 0 && !app.IsMailTo(flag.Arg(0)) {
		attachConsole()
		os.Exit(cli.Run(flag.Args(), *profile, os.Stdout, os.Stderr))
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
	// Before the mail cache opens: a new version that crashes there is
	// undone at the next start.
	mygo.Updater.JudgeStart()
	if mygo.App.WasOpenedAtLogin() {
		config.SettingsWait = kitset.Wait(true)
	}
	a, err := app.New(*profile != "")
	if err != nil {
		log.Print(err)
		mygo.App.WhenReady(func() {
			app.TellStartFailed(err)
			mygo.App.Quit()
		})
		mygo.App.Run()
		os.Exit(1)
	}
	logs, _ := mygo.App.Path(mygo.PathLogs)
	a.About = app.About{Version: mygo.App.Version(), Logs: logs, Portable: *profile != ""}
	if dir, err := mygo.App.Path(mygo.PathResources); err == nil {
		a.About.Licenses = filepath.Join(dir, "licenses.txt")
	}
	if err := protocol.HandleFunc("fumi", a.ServeFumi); err != nil {
		log.Fatal(err)
	}
	win := desk.NewMain(a.OpenWindow, nil)
	var updates *update.Updater
	// A mailto link opens a composer alone, as the system starts Fumi
	// with it or passes it to the Fumi running.
	mygo.App.OnOpenURL(a.OpenMailTo)
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		if !slices.ContainsFunc(args, app.IsMailTo) && desk.WantsWindow(args) {
			win.Show()
		}
	})
	openNotification := func(id string) {
		win.Show()
		a.OpenNotification(id)
	}
	mygo.App.OnNotificationClick(openNotification)
	mygo.App.OnNotificationAction(func(id, action string) {
		if !a.ActOnNotification(id, action) {
			openNotification(id)
		}
	})
	mygo.App.OnQuit(a.Close)
	mygo.App.WhenReady(func() {
		a.Start()
		updates = update.Start(func(version string) {
			title, body := updates.Message("Fumi", version)
			desk.Tell(win.Window(), "update", title, body)
		})
		a.About.Updates = func() { update.Control(updates) }
		updateItem := &mygo.MenuItem{Hidden: true, Click: func(*mygo.MenuItem, *mygo.Window) {
			if _, click := updates.TrayItem("Fumi", updates.Status()); click != nil {
				click()
			}
		}}
		updates.Watch(func(st update.Status) {
			label, _ := updates.TrayItem("Fumi", st)
			updateItem.SetLabel(label)
			updateItem.SetVisible(label != "")
		})
		if err := a.AddTray(trayIcon, trayUnread, win.Toggle, win.Show, updateItem); err != nil {
			log.Printf("tray: %v", err)
		}
		// At login it starts in the tray, to tell of new mail.
		if !mygo.App.WasOpenedAtLogin() && !slices.ContainsFunc(os.Args[1:], app.IsMailTo) {
			win.Show()
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// consoleWriter writes to the standard error, once attached to the
// console that started Fumi.
type consoleWriter struct{}

func (consoleWriter) Write(p []byte) (int, error) {
	attachConsole()
	return os.Stderr.Write(p)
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
	// Addresses and the profile folder name the user: a log shared in a
	// bug report names nobody.
	log.SetOutput(diag.Scrub(io.MultiWriter(os.Stderr, f)))
}
