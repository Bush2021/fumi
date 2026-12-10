package app

import (
	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"

	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/locales"
)

// OpenMailTo opens a composer with what a mailto link asks.
func (a *App) OpenMailTo(raw string) {
	if cm := a.mailToComposer(raw); cm != nil {
		a.openComposer(cm)
	}
}

// mailToComposer is a composer of what a mailto link asks, from the first
// account; nil without one.
func (a *App) mailToComposer(raw string) *composer {
	l, ok := mailmime.ParseMailTo(raw)
	if !ok || len(a.accounts.List) == 0 {
		return nil
	}
	cm := newComposer(a.accounts.List[0].ID, richtext.NewText(l.Body))
	cm.to.Set(l.To)
	cm.cc.Set(l.Cc)
	cm.bcc.Set(l.Bcc)
	cm.showCc.Set(len(l.Cc) > 0)
	cm.showBcc.Set(len(l.Bcc) > 0)
	cm.subject.Set(l.Subject)
	a.sign(cm)
	cm.focus = focusFirst
	if len(l.To) > 0 {
		cm.focus = focusBody
	}
	return cm
}

// IsMailTo tells a mailto link, as the system passes one to open.
func IsMailTo(arg string) bool {
	_, ok := mailmime.ParseMailTo(arg)
	return ok
}

// checkDefaultMail reads again whether Fumi opens mailto links, which the
// user may have changed in the system's settings.
func (a *App) checkDefaultMail() {
	if defaultMailSupported {
		a.mailDefault.Set(isDefaultMail())
	}
}

// defaultMailRow makes Fumi the app of mailto links, or says it is.
func (a *App) defaultMailRow() {
	if !defaultMailSupported {
		return
	}
	ui.DynamicOn(a.mailDefault.Get, func(on bool) {
		if on {
			kit.SettingRow(locales.SettingsDefaultMail(), "", func() {
				kit.Muted(locales.SettingsDefaultMailIs())
			}).Key("default-mail")
			return
		}
		kit.SettingRow(locales.SettingsDefaultMail(), defaultMailNote(), func() {
			kit.Button(locales.SettingsDefaultMailMake()).Key("make-default").OnClick(func() {
				if err := makeDefaultMail(); err != nil {
					a.fail(func() string { return locales.SettingsDefaultMailFailed(errorText(err)) })
				}
				a.checkDefaultMail()
			})
		}).Key("default-mail")
	})
}
