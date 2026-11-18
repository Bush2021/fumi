package app

import (
	"bytes"
	"image/color"
	"image/png"
	"log"

	"github.com/Bush2021/mygo-kit/desk"
	"github.com/egoist/mygo"
)

// trayIconSize is the size in pixels of the notification area's icons at
// 200%; Windows scales the icon down for smaller scales.
const trayIconSize = 32

// AddTray adds Fumi's icon to the notification area, which keeps it
// running, and telling of new mail, with its window closed. show shows the
// window.
func (a *App) AddTray(show func()) error {
	var icon bytes.Buffer
	if err := png.Encode(&icon, iconMail.Image(trayIconSize, trayIconSize, color.Black)); err != nil {
		return err
	}
	a.loginItem = &mygo.MenuItem{Label: "开机启动", Type: mygo.MenuItemCheckbox, Checked: mygo.App.OpenAtLogin(),
		Click: func(it *mygo.MenuItem, _ *mygo.Window) { a.setOpenAtLogin(it.Checked) }}
	_, err := desk.Tray(mygo.TrayOptions{
		ID:             "fumi",
		Icon:           icon.Bytes(),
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
	return err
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
