package app

import (
	"log"

	"github.com/Bush2021/mygo-kit/desk"
	"github.com/egoist/mygo"

	"github.com/Bush2021/fumi/internal/store"
)

// AddTray adds Fumi's icon to the notification area, which keeps it
// running, and telling of new mail, with its window closed. show shows the
// window. icon and unread are PNG templates, black shapes the system
// tints: unread is the icon while 重要 has unread mail.
func (a *App) AddTray(icon, unread []byte, show func()) error {
	a.loginItem = &mygo.MenuItem{Label: "开机启动", Type: mygo.MenuItemCheckbox, Checked: mygo.App.OpenAtLogin(),
		Click: func(it *mygo.MenuItem, _ *mygo.Window) { a.setOpenAtLogin(it.Checked) }}
	tray, err := desk.Tray(mygo.TrayOptions{
		ID:             "fumi",
		Icon:           icon,
		IconIsTemplate: true,
		ToolTip:        "Fumi",
		Menu: mygo.NewMenu([]*mygo.MenuItem{
			{Label: "写邮件", Click: func(*mygo.MenuItem, *mygo.Window) { a.compose() }},
			mygo.Separator(),
			a.loginItem,
			mygo.Separator(),
			{Label: "打开 Fumi", Click: func(*mygo.MenuItem, *mygo.Window) { show() }},
			{Label: "退出", Role: mygo.RoleQuit},
		}),
	}, show)
	if err != nil {
		return err
	}
	a.trayIcons = [2][]byte{icon, unread}
	a.setBadgeCount = mygo.App.SetBadgeCount
	a.setTrayIcon = func(png []byte) {
		if err := tray.SetIcon(png, true); err != nil {
			log.Printf("tray: %v", err)
		}
	}
	a.showUnread()
	return nil
}

// showUnread tells of the unread mail of 重要 outside the window: the
// count on the taskbar button, and a dot on the tray's icon.
func (a *App) showUnread() {
	n := a.unread()
	if a.setBadgeCount != nil && n != a.badge {
		a.badge = n
		a.setBadgeCount(n)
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

// unread counts the unread threads of every inbox's 重要.
func (a *App) unread() int {
	n := 0
	for _, acc := range a.accounts.List {
		for _, b := range a.boxes[acc.ID] {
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
		a.notice = "没能更改开机启动：" + err.Error()
	}
	a.openAtLogin = mygo.App.OpenAtLogin()
	if a.loginItem != nil {
		a.loginItem.SetChecked(a.openAtLogin)
	}
	if a.win != nil {
		a.win.Invalidate()
	}
}
