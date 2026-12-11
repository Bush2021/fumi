package app

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/Bush2021/mygo-kit/diag"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/locales"
)

// About is what Settings tells of Fumi itself.
type About struct {
	Version  string // "" in a build that mygo build did not make
	Licenses string // the path of licenses.txt
	// Updates shows, beside the version, the check for a newer one and
	// the restart into it.
	Updates func()
	// Logs is the folder of the log, "" for none; Portable says the data
	// is kept beside Fumi.
	Logs     string
	Portable bool
}

func (a *App) aboutSettings() {
	kit.Heading(locales.SettingsAbout())
	kit.Panel(func() {
		if a.About.Version != "" {
			kit.SettingRow(locales.AboutVersion(), "", func() {
				ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
					kit.Figure(ui.Text(a.About.Version).Selectable())
					if a.About.Updates != nil {
						a.About.Updates()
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
		kit.SettingRow(locales.AboutDiagnostics(), "", func() {
			ui.Row().Style(s.Gap(8)).Children(func() {
				kit.Button(locales.AboutCopy()).Key("copy-diagnostics").OnClick(func() {
					c := ui.Current()
					c.WriteClipboard(a.diagnostics())
					c.Toast(locales.AboutDiagnosticsCopied())
				})
				if a.About.Logs != "" {
					kit.Button(locales.AboutOpenLogs()).Key("open-logs").OnClick(func() {
						if err := mygo.Shell.OpenPath(a.About.Logs); err != nil {
							a.fail(func() string { return locales.ReaderOpenFailed(errorText(err)) })
						}
					})
				}
			})
		}).Key("diagnostics")
	})
}

// diagnostics is what Copy puts on the clipboard for a bug report: the
// version and system, and the kinds of accounts, never their addresses.
func (a *App) diagnostics() string {
	kinds := map[string]int{}
	for _, acc := range a.accounts.List {
		kinds[cmp.Or(acc.Kind, "imap")]++
	}
	var list []string
	for k, n := range kinds {
		list = append(list, fmt.Sprintf("%s %d", k, n))
	}
	slices.Sort(list)
	return diag.Report("Fumi", a.About.Version, a.About.Portable,
		diag.Field{Name: "Accounts", Value: cmp.Or(strings.Join(list, ", "), "none")},
	)
}
