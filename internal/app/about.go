package app

import (
	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/locales"
)

// About is what Settings tells of Fumi itself.
type About struct {
	Version      string // "" in a build that mygo build did not make
	Licenses     string // the path of licenses.txt
	CheckUpdates func()
}

func (a *App) aboutSettings() {
	kit.Heading(locales.SettingsAbout())
	kit.Panel(func() {
		if a.About.Version != "" {
			kit.SettingRow(locales.AboutVersion(), "", func() {
				ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
					kit.Figure(ui.Text(a.About.Version).Selectable())
					if a.About.CheckUpdates != nil {
						kit.Button(locales.AboutCheckUpdates()).Key("check-updates").OnClick(a.About.CheckUpdates)
					}
				})
			}).Key("version")
		}
		kit.SettingRow(locales.AboutLicenses(), "", func() {
			kit.Button(locales.AboutShow()).Key("licenses").OnClick(func() {
				if err := mygo.Shell.OpenPath(a.About.Licenses); err != nil {
					a.fail(func() string { return locales.ReaderOpenFailed(errorText(err)) })
				}
			})
		}).Key("licenses")
	})
}
