package app

import (
	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"
)

// clientSettings are the OAuth clients the user registered with Google and
// Microsoft, without which their accounts cannot sign in.
func (a *App) clientSettings(c *ui.Context) {
	kit.Heading(c, "Gmail 和 Microsoft 登录")
	s := a.settings
	kit.Panel(c, func() {
		for _, f := range []struct {
			key, label, detail string
			value              *string
			secret             bool
		}{
			{"google-id", "Google 客户端 ID", "Google Cloud 里「桌面应用」类型的 OAuth 客户端。", &s.GoogleClientID, false},
			{"google-secret", "Google 客户端密钥", "和客户端 ID 一起生成。", &s.GoogleClientSecret, true},
			{"microsoft-id", "Microsoft 客户端 ID", "Microsoft Entra 里注册的应用的「应用程序(客户端) ID」。", &s.MicrosoftClientID, false},
		} {
			kit.SettingRow(c.Key(f.key), f.label, f.detail, func() {
				in := ui.TextInput(c.Key("input"), f.value).Width(300).Label(f.label)
				if f.secret {
					in.Password()
				}
				if in.Changed() {
					a.saveSettings()
				}
			})
		}
	})
	kit.Muted(c, "改了这里，已经登录的账户不受影响：它们记着登录时用的客户端。")
}
