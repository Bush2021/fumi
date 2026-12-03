package app

import (
	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/locales"
)

// clientSettings are the OAuth clients the user registered with Google and
// Microsoft, without which their accounts cannot sign in.
func (a *App) clientSettings(c *ui.Context) {
	kit.Heading(c, locales.ClientsTitle())
	s := a.settings
	kit.Panel(c, func() {
		for _, f := range []struct {
			key, label, detail string
			value              *string
			secret             bool
		}{
			{"google-id", locales.ClientsGoogleID(), locales.ClientsGoogleIDNote(), &s.GoogleClientID, false},
			{"google-secret", locales.ClientsGoogleSecret(), "", &s.GoogleClientSecret, true},
			{"microsoft-id", locales.ClientsMicrosoftID(), locales.ClientsMicrosoftIDNote(), &s.MicrosoftClientID, false},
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
	kit.Muted(c, locales.ClientsNote())
}
