package app

import (
	"log"

	"github.com/Bush2021/mygo-kit/desk"
	"github.com/egoist/mygo"

	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// AddTray adds Fumi's icon to the notification area, which keeps it
// running, and telling of new mail, with its window closed. show shows the
// window. icon and unread are PNG templates, black shapes the system
// tints: unread is the icon while Primary has unread mail.
func (a *App) AddTray(icon, unread []byte, toggle, show func(), update *mygo.MenuItem) error {
	a.loginItem = &mygo.MenuItem{Label: locales.SettingsOpenAtLogin(), Type: mygo.MenuItemCheckbox, Checked: mygo.App.OpenAtLogin(),
		Click: func(it *mygo.MenuItem, _ *mygo.Window) {
			on := it.Checked
			a.post(func() { a.setOpenAtLogin(on) })
		}}
	compose := &mygo.MenuItem{Label: locales.Compose(), Click: func(*mygo.MenuItem, *mygo.Window) { a.post(a.compose) }}
	open := &mygo.MenuItem{Label: locales.TrayOpen(), Click: func(*mygo.MenuItem, *mygo.Window) { show() }}
	quit := &mygo.MenuItem{Label: locales.TrayQuit(), Role: mygo.RoleQuit}
	tray, err := desk.Tray(mygo.TrayOptions{
		ID:             "fumi",
		Icon:           icon,
		IconIsTemplate: true,
		ToolTip:        "Fumi",
		Menu: mygo.NewMenu([]*mygo.MenuItem{
			compose,
			mygo.Separator(),
			a.loginItem,
			mygo.Separator(),
			open,
			update,
			quit,
		}),
	}, toggle)
	if err != nil {
		return err
	}
	mygo.App.OnLocaleChanged(func(string) {
		a.loginItem.SetLabel(locales.SettingsOpenAtLogin())
		compose.SetLabel(locales.Compose())
		open.SetLabel(locales.TrayOpen())
		quit.SetLabel(locales.TrayQuit())
	})
	a.trayIcons = [2][]byte{icon, unread}
	a.setTrayTip = tray.SetToolTip
	a.setBadgeCount = mygo.App.SetBadgeCount
	a.setTrayIcon = func(png []byte) {
		if err := tray.SetIcon(png, true); err != nil {
			log.Printf("tray: %v", err)
		}
	}
	a.showUnread()
	return nil
}

// showUnread tells of the unread mail of Primary outside the window: the
// count on the taskbar button, and a dot on the tray's icon.
func (a *App) showUnread() {
	n := a.unread()
	if a.setBadgeCount != nil && n != a.badge {
		a.badge = n
		a.setBadgeCount(n)
	}
	if tip := trayTip(n); a.setTrayTip != nil && tip != a.trayTip {
		a.trayTip = tip
		a.setTrayTip(tip)
	}
	dot := n > 0
	if a.setTrayIcon == nil || dot == a.trayDot {
		return
	}
	a.trayDot = dot
	if dot {
		a.setTrayIcon(a.trayIcons[1])
	} else {
		a.setTrayIcon(a.trayIcons[0])
	}
}

// unread counts the unread threads of every inbox's Primary.
func (a *App) unread() int {
	n := 0
	boxes := a.boxes.Get()
	for _, acc := range a.shownAccounts.Get().List {
		for _, b := range boxes[acc.ID] {
			if b.Role == store.RoleInbox {
				n += b.Unread
			}
		}
	}
	return n
}

// setOpenAtLogin makes Fumi start at login, or not, and shows what is so
// in the tray's menu and in Settings.
func (a *App) setOpenAtLogin(on bool) {
	if err := mygo.App.SetOpenAtLogin(on); err != nil {
		log.Printf("starting at login: %v", err)
		a.fail(func() string { return locales.TrayOpenAtLoginFailed(err.Error()) })
	}
	on = mygo.App.OpenAtLogin()
	a.openAtLogin.Set(on)
	if a.loginItem != nil {
		a.loginItem.SetChecked(on)
	}
}

// trayTip is the tray icon's tooltip, which says how much is unread.
func trayTip(unread int) string {
	if unread == 0 {
		return "Fumi"
	}
	return locales.TrayUnread(unread)
}
