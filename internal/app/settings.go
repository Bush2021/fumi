package app

import (
	kit "github.com/Bush2021/mygo-kit"
	"github.com/Bush2021/mygo-kit/desk"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/discover"
	"github.com/Bush2021/fumi/internal/imapsync"
)

var themes = []string{desk.ThemeSystem, desk.ThemeLight, desk.ThemeDark}

func (a *App) settingsPage(c *ui.Context) {
	kit.NarrowPage(c, func() {
		kit.Title(c, "设置")
		theme := 0
		for i, name := range themes {
			if name == a.settings.Theme {
				theme = i
			}
		}
		kit.Panel(c, func() {
			kit.SettingRow(c, "主题", "", func() {
				if kit.Segmented(c, "theme", &theme, "跟随系统", "浅色", "深色").Changed() {
					a.settings.Theme = themes[theme]
					desk.ShowTheme(a.settings.Theme)
					a.saveSettings()
				}
			})
		})
		kit.Panel(c, func() {
			kit.SettingRow(c.Key("notify"), "新邮件通知", "只通知「重要」里的新邮件。", func() {
				on := !a.settings.Quiet
				if ui.Switch(c, &on).Label("新邮件通知").Changed() {
					a.settings.Quiet = !on
					a.saveSettings()
				}
			})
			kit.SettingRow(c.Key("login"), "开机启动", "登录 Windows 时在托盘里启动，不打开窗口。", func() {
				on := a.openAtLogin
				if ui.Switch(c, &on).Label("开机启动").Changed() {
					a.setOpenAtLogin(on)
				}
			})
		})
		kit.Heading(c, "账户")
		kit.Panel(c, func() {
			for _, acc := range a.accounts.List {
				detail := "IMAP " + discover.Label(acc.IMAP)
				if acc.SMTP.Host != "" {
					detail += " · SMTP " + discover.Label(acc.SMTP)
				} else {
					detail += " · 还没有发信服务器"
				}
				if r := a.engines[acc.ID]; r != nil && r.status.Err != nil &&
					(r.status.State == imapsync.Failed || r.status.State == imapsync.Offline) {
					detail = errorText(r.status.Err)
				}
				id := acc.ID
				kit.SettingRow(c.Key(id), acc.Label(), detail, func() {
					if ui.Button(c.Key("smtp"), "发信服务器…").Clicked() {
						a.editSMTP(acc)
					}
					ui.Button(c.Key("remove"), "移除").OnClick(func() { a.removeAccount(id) })
				})
			}
			kit.SettingRow(c.Key("add"), "添加账户", "Fumi 现在读 IMAP 邮箱：自建的服务器，或支持 IMAP 的服务商。", func() {
				if ui.Button(c, "添加…").Clicked() {
					a.form.start()
				}
			})
		})
	})
}
