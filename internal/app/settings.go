package app

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/Bush2021/mygo-kit/desk"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/discover"
	"github.com/Bush2021/fumi/locales"
)

var themes = []string{desk.ThemeSystem, desk.ThemeLight, desk.ThemeDark}

func (a *App) settingsPage() {
	kit.NarrowPage(func() {
		back := a.back
		kit.PageTitle(locales.SettingsTitle(), &kit.Back{Parent: a.navName(back), Label: locales.SettingsBack(), Go: func() { a.nav.Set(back) }})
		if a.settings.Unread() {
			ui.Text(locales.SettingsUnread()).Style(s.TextColor(s.Palette.Danger), s.Padding(0, 0, 12)).Selectable()
		}
		a.lookSettings()
		a.mailSettings()
		kit.Heading(locales.SettingsAccounts())
		// Removing an account deletes its password and its mail kept here,
		// which the user can't take back.
		removing, asking := ui.NewSignal(""), ui.NewSignal(false)
		ui.AlertDialog(asking, func() string {
			acc, _ := a.account(removing.Get())
			return locales.AccountRemoveTitle(acc.Label())
		}, locales.AccountRemoveBody(),
			ui.AlertButton{Label: locales.Cancel()},
			ui.AlertButton{Label: locales.Remove(), Destructive: true, OnClick: func() { a.removeAccount(removing.Peek()) }})
		ask := func(id string) {
			removing.Set(id)
			asking.Set(true)
		}
		kit.Panel(func() {
			ui.For(func() []config.Account { return a.shownAccounts.Get().List }, func(acc config.Account) string { return acc.ID }, func(acc config.Account) {
				a.accountRow(acc.ID, ask)
			})
			kit.SettingRow(locales.AccountAdd(), "", func() {
				kit.Button(locales.SettingsAddAccountButton()).OnClick(a.form.start)
			}).Key("add")
		})
		a.templateSettings()
		a.rulesSettings()
		a.blockedSettings()
		a.clientSettings()
		a.cacheSettings()
		a.aboutSettings()
	})
}

func (a *App) lookSettings() {
	langs := locales.Catalog.Languages()
	names := []string{locales.SettingsLanguageSystem()}
	for _, l := range langs {
		names = append(names, i18n.Autonym(l))
	}
	if !slices.Contains(names, a.languageName.Peek()) {
		// First shown, or the system's label changed with the language.
		a.languageName.Set(names[slices.Index(langs, a.language)+1])
	}
	theme := ui.NewSignal(max(slices.Index(themes, a.settings.Theme), 0))
	kit.Panel(func() {
		kit.SettingRow(locales.SettingsLanguage(), "", func() {
			kit.Select(a.languageName, names, func() {
				a.language = ""
				if i := slices.Index(names, a.languageName.Peek()); i > 0 {
					a.language = langs[i-1]
				}
				mygo.App.SetLocale(a.language)
			}).Key("language").Label(locales.SettingsLanguage())
		}).Key("language")
		kit.SettingRow(locales.SettingsTheme(), "", func() {
			kit.Segmented("theme", theme, locales.SettingsThemeSystem(), locales.SettingsThemeLight(), locales.SettingsThemeDark()).OnChange(func() {
				a.settings.Theme = themes[theme.Peek()]
				desk.ShowTheme(a.settings.Theme)
				a.saveSettings()
			})
		})
	})
}

// settingSwitch is a row with a switch, which sets what it says in the
// settings and saves them.
func (a *App) settingSwitch(key, label, detail string, on bool, set func(on bool)) {
	sw := ui.NewSignal(on)
	kit.SettingRow(label, detail, func() {
		ui.Switch(sw, "").Label(label).OnChange(func() {
			set(sw.Peek())
			a.saveSettings()
		})
	}).Key(key)
}

func (a *App) mailSettings() {
	kit.Panel(func() {
		tabs := ui.NewSignal(!a.settings.OneInbox)
		kit.SettingRow(locales.SettingsInboxTabs(), locales.SettingsInboxTabsNote(), func() {
			ui.Switch(tabs, "").Label(locales.SettingsInboxTabs()).OnChange(func() {
				a.settings.OneInbox = !tabs.Peek()
				a.saveSettings()
				a.reload()
			})
		}).Key("tabs")
		ui.DynamicOn(func() bool { return a.shownSettings.Get().OneInbox }, func(one bool) {
			detail := locales.SettingsNotifyNote()
			if one {
				detail = ""
			}
			a.settingSwitch("notify", locales.SettingsNotify(), detail, !a.settings.Quiet, func(on bool) { a.settings.Quiet = !on })
		})
		a.settingSwitch("remote", locales.SettingsRemoteImages(), locales.SettingsRemoteImagesNote(), !a.settings.AskRemote, func(on bool) { a.settings.AskRemote = !on })
		a.settingSwitch("send-archive", locales.SettingsSendArchive(), "", a.settings.SendArchive, func(on bool) { a.settings.SendArchive = on })
		readLabels := []string{locales.SettingsReadAtOnce(), locales.SettingsReadAfterSeconds(2), locales.SettingsReadAfterSeconds(5), locales.SettingsReadNever()}
		read := ui.NewSignal(max(slices.Index(readChoices, a.settings.ReadAfter), 0))
		kit.SettingRow(locales.SettingsReadAfter(), "", func() {
			kit.Segmented("read-after", read, readLabels...).OnChange(func() {
				a.settings.ReadAfter = readChoices[read.Peek()]
				a.saveSettings()
			})
		}).Key("read-after")
		undo := ui.NewSignal(max(slices.Index(undoChoices, int(a.undoSend()/time.Second)), 0))
		undoLabels := make([]string, len(undoChoices))
		for i, n := range undoChoices {
			undoLabels[i] = locales.SettingsUndoSendSeconds(n)
		}
		kit.SettingRow(locales.SettingsUndoSend(), "", func() {
			kit.Segmented("undo", undo, undoLabels...).OnChange(func() {
				a.settings.UndoSend = undoChoices[undo.Peek()]
				a.saveSettings()
			})
		}).Key("undo")
		loginNote := locales.SettingsOpenAtLoginNoteTray()
		if runtime.GOOS == "darwin" {
			loginNote = locales.SettingsOpenAtLoginNoteMenuBar()
		}
		kit.SettingRow(locales.SettingsOpenAtLogin(), loginNote, func() {
			ui.Switch(a.openAtLogin, "").Label(locales.SettingsOpenAtLogin()).OnChange(func() {
				a.setOpenAtLogin(a.openAtLogin.Peek())
			})
		}).Key("login")
		a.defaultMailRow()
	})
}

// accountLine is what an account's row of Settings says and offers.
type accountLine struct {
	label, detail, color, short string
	kind                        string
	several                     bool // there are other accounts, so it has a color
	signIn                      bool // it offers to sign in again
}

func (a *App) accountLine(id string) accountLine {
	list := a.shownAccounts.Get().List
	i := slices.IndexFunc(list, func(acc config.Account) bool { return acc.ID == id })
	if i < 0 {
		return accountLine{}
	}
	acc := list[i]
	detail := "IMAP " + discover.Label(acc.IMAP)
	switch {
	case acc.Kind != config.KindIMAP:
		detail = kindName(acc.Kind)
	case acc.SMTP.Host != "":
		detail += " · SMTP " + discover.Label(acc.SMTP)
	default:
		detail += " · " + locales.SettingsNoSmtp()
	}
	failed := false
	if r := a.engines[id]; r != nil {
		if st := r.status.Get(); st.Err != nil && (st.State == backend.Failed || st.State == backend.Offline) {
			detail = errorText(st.Err)
			failed = st.State == backend.Failed
		}
	}
	return accountLine{label: acc.Label(), detail: detail, color: acc.Color, short: acc.Short, kind: acc.Kind, several: len(list) > 1,
		signIn: acc.Kind != config.KindIMAP && (failed || a.signing.Get() == id)}
}

func (a *App) accountRow(id string, remove func(id string)) {
	ui.DynamicOn(func() accountLine { return a.accountLine(id) }, func(line accountLine) {
		if line.label == "" {
			return
		}
		kit.SettingRow(line.label, line.detail, func() {
			if line.several {
				short := ui.NewSignal(line.short)
				save := func() {
					if v := strings.TrimSpace(short.Peek()); v != line.short {
						a.setAccountShort(id, v)
					}
				}
				in := ui.TextInput(short).Placeholder(locales.SettingsShortName()).OnSubmit(save)
				in.Key("short").Label(locales.SettingsShortName()).Tooltip(locales.SettingsShortNameNote()).Style(s.Width(96)).OnFocusLeave(save)
				color := ui.NewSignal(s.Hex(line.color))
				ui.ColorWell(color).Key("color").Label(locales.SettingsAccountColor()).Tooltip(locales.SettingsAccountColorTip()).OnChange(func() {
					a.setAccountColor(id, color.Peek())
				})
			}
			withAccount := func(fn func(config.Account)) func() {
				return func() {
					if acc, ok := a.account(id); ok {
						fn(acc)
					}
				}
			}
			kit.Button(locales.SettingsIdentitiesButton()).Key("identities").OnClick(withAccount(a.editIdentities))
			kit.Button(locales.SettingsSignatureButton()).Key("signature").OnClick(withAccount(a.editSignature))
			switch {
			case line.kind == config.KindIMAP:
				kit.Button(locales.SettingsServersButton()).Key("servers").OnClick(withAccount(a.editServers))
			case line.signIn:
				kit.Button(locales.SignInAgain()).Key("signin").Disabled(func() bool { return a.signing.Get() != "" }).OnClick(func() {
					a.signIn(line.kind, id)
				})
			}
			kit.Button(locales.Remove()).Key("remove").OnClick(func() { remove(id) })
		}).Key(id)
	})
}

func (a *App) setAccountColor(id string, c s.Color) {
	for i := range a.accounts.List {
		if a.accounts.List[i].ID == id {
			a.accounts.List[i].Color = fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
		}
	}
	if err := a.saveAccounts(); err != nil {
		a.fail(func() string { return locales.CouldNotSave(err.Error()) })
	}
}

func (a *App) setAccountShort(id, short string) {
	for i := range a.accounts.List {
		if a.accounts.List[i].ID == id {
			a.accounts.List[i].Short = short
		}
	}
	if err := a.saveAccounts(); err != nil {
		a.fail(func() string { return locales.CouldNotSave(err.Error()) })
	}
}

// identityForm is the dialog that names an account's sender and lists its
// other addresses.
type identityForm struct {
	open    *ui.Signal[bool]
	account string
	email   string
	name    *ui.Signal[string]
	aliases *ui.Signal[[]aliasRow]
	err     *ui.Signal[string]
	rows    int // how many alias rows were made, to key the next
}

// aliasRow is an address of the identity dialog's list.
type aliasRow struct {
	id          int
	name, email *ui.Signal[string]
}

func (f *identityForm) init() {
	if f.open != nil {
		return
	}
	f.open, f.name, f.err = ui.NewSignal(false), ui.NewSignal(""), ui.NewSignal("")
	f.aliases = ui.NewSignalFunc([]aliasRow(nil), nil)
}

func (f *identityForm) row(id config.Identity) aliasRow {
	f.rows++
	return aliasRow{f.rows, ui.NewSignal(id.Name), ui.NewSignal(id.Email)}
}

func (a *App) editIdentities(acc config.Account) {
	f := &a.idForm
	f.init()
	f.account, f.email = acc.ID, acc.Email
	f.name.Set(acc.Name)
	var rows []aliasRow
	for _, id := range acc.Aliases {
		rows = append(rows, f.row(id))
	}
	f.aliases.Set(rows)
	f.err.Set("")
	f.open.Set(true)
}

func (a *App) identityDialog() {
	f := &a.idForm
	f.init()
	ui.Dialog(f.open, func(ui.Element) {
		ui.Column().Style(s.Width(520), s.Gap(14)).Children(func() {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(locales.SettingsIdentitiesTitle()).Style(s.FontSize(20), s.FontWeight(600))
				kit.Muted(f.email)
			})
			ui.Field(locales.SettingsDisplayName(), func() {
				ui.TextInput(f.name).Placeholder(locales.SettingsDisplayNameHint()).Key("name").AutoFocus().Label(locales.SettingsDisplayName())
			})
			ui.Text(locales.SettingsAliases()).Style(s.FontWeight(600))
			kit.Muted(locales.SettingsAliasesNote())
			ui.For(f.aliases, func(r aliasRow) int { return r.id }, func(r aliasRow) {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.TextInput(r.name).Placeholder(locales.SettingsAliasName()).Key("alias-name").Label(locales.SettingsAliasNameLabel()).Style(s.Width(150))
					ui.TextInput(r.email).Placeholder(locales.SettingsAliasAddress()).Key("alias-email").Label(locales.SettingsAliasAddressLabel()).Style(s.Grow(1))
					kit.IconButton("remove", iconClose, locales.SettingsRemoveAlias(), "").OnClick(func() {
						f.aliases.Set(slices.DeleteFunc(slices.Clone(f.aliases.Peek()), func(x aliasRow) bool { return x.id == r.id }))
					})
				})
			})
			kit.Button(locales.SettingsAddAlias()).Key("add-alias").Style(s.AlignSelf(s.Start)).OnClick(func() {
				f.aliases.Set(append(slices.Clone(f.aliases.Peek()), f.row(config.Identity{Name: f.name.Peek()})))
			})
			ui.Show(func() bool { return f.err.Get() != "" }, func() {
				ui.Text(f.err).Style(s.TextColor(s.Palette.Danger)).Selectable()
			})
			ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
				kit.Button(locales.Cancel()).OnClick(func() { f.open.Set(false) })
				ui.PrimaryButton(locales.Save()).OnClick(a.saveIdentities)
			})
		})
	})
}

func (a *App) saveIdentities() {
	f := &a.idForm
	var aliases []config.Identity
	seen := map[string]bool{strings.ToLower(f.email): true}
	for _, r := range f.aliases.Peek() {
		id := config.Identity{Name: strings.TrimSpace(r.name.Peek()), Email: strings.ToLower(strings.TrimSpace(r.email.Peek()))}
		if id.Email == "" {
			continue
		}
		if ad, err := parseToken(id.Email); err != nil || ad.Name != "" {
			f.err.Set(locales.SettingsNotAnAddress(id.Email))
			return
		}
		if seen[id.Email] {
			continue
		}
		seen[id.Email] = true
		aliases = append(aliases, id)
	}
	for i := range a.accounts.List {
		if a.accounts.List[i].ID == f.account {
			a.accounts.List[i].Name = strings.TrimSpace(f.name.Peek())
			a.accounts.List[i].Aliases = aliases
		}
	}
	if err := a.saveAccounts(); err != nil {
		f.err.Set(locales.CouldNotSave(err.Error()))
		return
	}
	f.open.Set(false)
}

// signatureForm is the dialog that writes an account's signature.
type signatureForm struct {
	open    *ui.Signal[bool]
	account string
	label   string
	doc     *richtext.Document
	bar     formatBar
	body    ui.Element
	err     *ui.Signal[string]
}

func (f *signatureForm) init() {
	if f.open == nil {
		f.open, f.err = ui.NewSignal(false), ui.NewSignal("")
	}
}

func (a *App) editSignature(acc config.Account) {
	t := richtext.NewText("")
	if acc.Signature != "" {
		t = richtext.ParseHTML(acc.Signature)
	}
	f := &a.sigForm
	f.init()
	f.account, f.label, f.doc = acc.ID, acc.Label(), richtext.NewDocument(t)
	f.err.Set("")
	f.open.Set(true)
}

func (a *App) signatureDialog() {
	f := &a.sigForm
	f.init()
	// The panel is made as it opens, after editSignature made the document.
	ui.Dialog(f.open, func(ui.Element) {
		ui.Column().Style(s.Width(520), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(locales.SettingsSignature()).Style(s.FontSize(20), s.FontWeight(600))
				kit.Muted(f.label)
			})
			formatToolbar(f.doc, &f.bar, &f.body, nil)
			richtext.Editor(f.doc, richtext.EditorOptions{
				Label: locales.SettingsSignature(), Placeholder: locales.SettingsSignatureHint(),
				OnLinkCommand: func() { f.bar.openLink(f.doc) },
			}).Key("signature").Style(s.Width(s.Fill), s.Height(180)).Ref(&f.body).AutoFocus()
			ui.Show(func() bool { return f.err.Get() != "" }, func() {
				ui.Text(f.err).Style(s.TextColor(s.Palette.Danger)).Selectable()
			})
			ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
				kit.Button(locales.Cancel()).OnClick(func() { f.open.Set(false) })
				ui.PrimaryButton(locales.Save()).OnClick(a.saveSignature)
			})
		})
	})
}

func (a *App) saveSignature() {
	f := &a.sigForm
	text := f.doc.Text()
	html := ""
	if strings.TrimSpace(text.PlainText()) != "" {
		html = strings.TrimPrefix(text.HTML(), `<meta charset="utf-8">`)
	}
	for i := range a.accounts.List {
		if a.accounts.List[i].ID == f.account {
			a.accounts.List[i].Signature = html
		}
	}
	if err := a.saveAccounts(); err != nil {
		f.err.Set(locales.CouldNotSave(err.Error()))
		return
	}
	f.open.Set(false)
}
