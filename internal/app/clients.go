package app

import (
	kit "github.com/Bush2021/mygo-kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/locales"
)

// clientSettings are the OAuth clients the user registered with Google and
// Microsoft, without which their accounts cannot sign in.
func (a *App) clientSettings() {
	kit.Heading(locales.ClientsTitle())
	st := a.settings
	kit.Panel(func() {
		for _, f := range []struct {
			key, label, detail string
			value              *string
			secret             bool
		}{
			{"google-id", locales.ClientsGoogleID(), locales.ClientsGoogleIDNote(), &st.GoogleClientID, false},
			{"google-secret", locales.ClientsGoogleSecret(), "", &st.GoogleClientSecret, true},
			{"microsoft-id", locales.ClientsMicrosoftID(), locales.ClientsMicrosoftIDNote(), &st.MicrosoftClientID, false},
		} {
			kit.SettingRow(f.label, f.detail, func() {
				value := ui.NewSignal(*f.value)
				ui.TextInput(value).Keyboard(ui.KeyboardASCII).Password(f.secret).Key("input").Label(f.label).Style(s.Width(300)).OnChange(func() {
					*f.value = value.Peek()
					a.saveSettings()
				})
			}).Key(f.key)
		}
	})
	kit.Muted(locales.ClientsNote())
}
