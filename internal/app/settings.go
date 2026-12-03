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
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/discover"
	"github.com/Bush2021/fumi/locales"
)

var themes = []string{desk.ThemeSystem, desk.ThemeLight, desk.ThemeDark}

func (a *App) settingsPage(c *ui.Context) {
	kit.NarrowPage(c, func() {
		kit.PageTitle(c, locales.SettingsTitle(), &kit.Back{Parent: a.navName(a.back), Label: locales.SettingsBack(), Go: func() { a.nav = a.back }})
		theme := 0
		for i, name := range themes {
			if name == a.settings.Theme {
				theme = i
			}
		}
		langs := locales.Catalog.Languages()
		names := []string{locales.SettingsLanguageSystem()}
		for _, l := range langs {
			names = append(names, i18n.Autonym(l))
		}
		if !slices.Contains(names, a.languageName) {
			// First shown, or the system's label changed with the language.
			a.languageName = names[slices.Index(langs, a.language)+1]
		}
		kit.Panel(c, func() {
			kit.SettingRow(c.Key("language"), locales.SettingsLanguage(), "", func() {
				kit.Select(c.Key("language"), &a.languageName, names, func() {
					a.language = ""
					if i := slices.Index(names, a.languageName); i > 0 {
						a.language = langs[i-1]
					}
					mygo.App.SetLocale(a.language)
				}).Label(locales.SettingsLanguage())
			})
			kit.SettingRow(c, locales.SettingsTheme(), "", func() {
				if kit.Segmented(c, "theme", &theme, locales.SettingsThemeSystem(), locales.SettingsThemeLight(), locales.SettingsThemeDark()).Changed() {
					a.settings.Theme = themes[theme]
					desk.ShowTheme(a.settings.Theme)
					a.saveSettings()
				}
			})
		})
		kit.Panel(c, func() {
			kit.SettingRow(c.Key("tabs"), locales.SettingsInboxTabs(), locales.SettingsInboxTabsNote(), func() {
				on := !a.settings.OneInbox
				if ui.Switch(c, &on).Label(locales.SettingsInboxTabs()).Changed() {
					a.settings.OneInbox = !on
					a.saveSettings()
					a.reload()
				}
			})
			notifyDetail := locales.SettingsNotifyNote()
			if a.settings.OneInbox {
				notifyDetail = ""
			}
			kit.SettingRow(c.Key("notify"), locales.SettingsNotify(), notifyDetail, func() {
				on := !a.settings.Quiet
				if ui.Switch(c, &on).Label(locales.SettingsNotify()).Changed() {
					a.settings.Quiet = !on
					a.saveSettings()
				}
			})
			kit.SettingRow(c.Key("remote"), locales.SettingsRemoteImages(), locales.SettingsRemoteImagesNote(), func() {
				on := !a.settings.AskRemote
				if ui.Switch(c, &on).Label(locales.SettingsRemoteImages()).Changed() {
					a.settings.AskRemote = !on
					a.saveSettings()
				}
			})
			undo := max(slices.Index(undoChoices, int(a.undoSend()/time.Second)), 0)
			undoLabels := make([]string, len(undoChoices))
			for i, s := range undoChoices {
				undoLabels[i] = locales.SettingsUndoSendSeconds(s)
			}
			kit.SettingRow(c.Key("undo"), locales.SettingsUndoSend(), "", func() {
				if kit.Segmented(c, "undo", &undo, undoLabels...).Changed() {
					a.settings.UndoSend = undoChoices[undo]
					a.saveSettings()
				}
			})
			loginNote := locales.SettingsOpenAtLoginNoteTray()
			if runtime.GOOS == "darwin" {
				loginNote = locales.SettingsOpenAtLoginNoteMenuBar()
			}
			kit.SettingRow(c.Key("login"), locales.SettingsOpenAtLogin(), loginNote, func() {
				on := a.openAtLogin
				if ui.Switch(c, &on).Label(locales.SettingsOpenAtLogin()).Changed() {
					a.setOpenAtLogin(on)
				}
			})
		})
		kit.Heading(c, locales.SettingsAccounts())
		kit.Panel(c, func() {
			for _, acc := range a.accounts.List {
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
				if r := a.engines[acc.ID]; r != nil && r.status.Err != nil &&
					(r.status.State == backend.Failed || r.status.State == backend.Offline) {
					detail = errorText(r.status.Err)
					failed = r.status.State == backend.Failed
				}
				id := acc.ID
				kit.SettingRow(c.Key(id), acc.Label(), detail, func() {
					if len(a.accounts.List) > 1 {
						color := ui.Hex(acc.Color)
						if ui.ColorWell(c.Key("color"), &color).Label(locales.SettingsAccountColor()).Tooltip(locales.SettingsAccountColorTip()).Changed() {
							a.setAccountColor(id, color)
						}
					}
					if kit.Button(c.Key("identities"), locales.SettingsIdentitiesButton()).Clicked() {
						a.editIdentities(acc)
					}
					if kit.Button(c.Key("signature"), locales.SettingsSignatureButton()).Clicked() {
						a.editSignature(acc)
					}
					switch {
					case acc.Kind == config.KindIMAP:
						if kit.Button(c.Key("servers"), locales.SettingsServersButton()).Clicked() {
							a.editServers(acc)
						}
					case failed || a.signing == id:
						if kit.Button(c.Key("signin"), locales.SignInAgain()).Disabled(a.signing != "").Clicked() {
							a.signIn(acc.Kind, id)
						}
					}
					kit.Button(c.Key("remove"), locales.Remove()).OnClick(func() { a.removeAccount(id) })
				})
			}
			kit.SettingRow(c.Key("add"), locales.AccountAdd(), "", func() {
				if kit.Button(c, locales.SettingsAddAccountButton()).Clicked() {
					a.form.start()
				}
			})
		})
		a.templateSettings(c)
		a.blockedSettings(c)
		a.clientSettings(c)
	})
}

func (a *App) setAccountColor(id string, c ui.Color) {
	for i := range a.accounts.List {
		if a.accounts.List[i].ID == id {
			a.accounts.List[i].Color = fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
		}
	}
	if err := a.accounts.Save(); err != nil {
		a.fail(func() string { return locales.CouldNotSave(err.Error()) })
	}
}

// identityForm is the dialog that names an account's sender and lists its
// other addresses.
type identityForm struct {
	open    bool
	account string
	email   string
	name    string
	aliases []config.Identity
	err     string
}

func (a *App) editIdentities(acc config.Account) {
	a.idForm = identityForm{open: true, account: acc.ID, email: acc.Email, name: acc.Name, aliases: slices.Clone(acc.Aliases)}
}

func (a *App) identityDialog(c *ui.Context) {
	f := &a.idForm
	if !f.open {
		return
	}
	t := c.Theme()
	ui.Modal(c, &f.open, func() {
		ui.Column(c).Width(520).Gap(14).Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, locales.SettingsIdentitiesTitle()).FontSize(20).FontWeight(600)
				kit.Muted(c, f.email)
			})
			ui.Field(c, locales.SettingsDisplayName(), func() {
				ui.TextInput(c.Key("name"), &f.name).AutoFocus().Placeholder(locales.SettingsDisplayNameHint()).Label(locales.SettingsDisplayName())
			})
			ui.Text(c, locales.SettingsAliases()).FontWeight(600)
			kit.Muted(c, locales.SettingsAliasesNote())
			for i := range f.aliases {
				ui.Row(c.Key(i)).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c.Key("alias-name"), &f.aliases[i].Name).Placeholder(locales.SettingsAliasName()).Label(locales.SettingsAliasNameLabel()).Width(150)
					ui.TextInput(c.Key("alias-email"), &f.aliases[i].Email).Placeholder(locales.SettingsAliasAddress()).Label(locales.SettingsAliasAddressLabel()).Grow(1)
					if kit.IconButton(c, "remove", iconClose, locales.SettingsRemoveAlias(), "").Clicked() {
						f.aliases = slices.Delete(slices.Clone(f.aliases), i, i+1)
					}
				})
			}
			if kit.Button(c.Key("add-alias"), locales.SettingsAddAlias()).AlignSelf(ui.Start).Clicked() {
				f.aliases = append(f.aliases, config.Identity{Name: f.name})
			}
			if f.err != "" {
				ui.Text(c, f.err).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if kit.Button(c, locales.Cancel()).Clicked() {
					f.open = false
				}
				if ui.PrimaryButton(c, locales.Save()).Clicked() {
					a.saveIdentities()
				}
			})
		})
	})
}

func (a *App) saveIdentities() {
	f := &a.idForm
	var aliases []config.Identity
	seen := map[string]bool{strings.ToLower(f.email): true}
	for _, id := range f.aliases {
		id.Name, id.Email = strings.TrimSpace(id.Name), strings.ToLower(strings.TrimSpace(id.Email))
		if id.Email == "" {
			continue
		}
		if ad, err := parseToken(id.Email); err != nil || ad.Name != "" {
			f.err = locales.SettingsNotAnAddress(id.Email)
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
			a.accounts.List[i].Name = strings.TrimSpace(f.name)
			a.accounts.List[i].Aliases = aliases
		}
	}
	if err := a.accounts.Save(); err != nil {
		f.err = locales.CouldNotSave(err.Error())
		return
	}
	f.open = false
}

// signatureForm is the dialog that writes an account's signature.
type signatureForm struct {
	open    bool
	account string
	label   string
	doc     *richtext.Document
	bar     formatBar
	body    ui.Handle
	err     string
}

func (a *App) editSignature(acc config.Account) {
	t := richtext.NewText("")
	if acc.Signature != "" {
		t = richtext.ParseHTML(acc.Signature)
	}
	a.sigForm = signatureForm{open: true, account: acc.ID, label: acc.Label(), doc: richtext.NewDocument(t)}
	a.sigForm.body.Focus()
}

func (a *App) signatureDialog(c *ui.Context) {
	f := &a.sigForm
	if !f.open {
		return
	}
	t := c.Theme()
	ui.Modal(c, &f.open, func() {
		ui.Column(c).Width(560).Gap(12).Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, locales.SettingsSignature()).FontSize(20).FontWeight(600)
				kit.Muted(c, f.label)
			})
			formatToolbar(c, f.doc, &f.bar, &f.body, nil)
			richtext.Editor(c.Key("signature"), f.doc, richtext.EditorOptions{
				Label: locales.SettingsSignature(), Placeholder: locales.SettingsSignatureHint(),
				OnLinkCommand: func() { f.bar.openLink(f.doc) },
			}).FillWidth().Height(180).Bind(&f.body)
			if f.err != "" {
				ui.Text(c, f.err).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if kit.Button(c, locales.Cancel()).Clicked() {
					f.open = false
				}
				if ui.PrimaryButton(c, locales.Save()).Clicked() {
					a.saveSignature()
				}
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
	if err := a.accounts.Save(); err != nil {
		f.err = locales.CouldNotSave(err.Error())
		return
	}
	f.open = false
}
