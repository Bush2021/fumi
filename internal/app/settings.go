package app

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/Bush2021/mygo-kit/desk"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/discover"
)

var themes = []string{desk.ThemeSystem, desk.ThemeLight, desk.ThemeDark}

func (a *App) settingsPage(c *ui.Context) {
	kit.NarrowPage(c, func() {
		kit.PageTitle(c, "设置", &kit.Back{Parent: a.navName(a.back), Label: "返回", Go: func() { a.nav = a.back }})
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
			kit.SettingRow(c.Key("tabs"), "收件箱分类", "按重要、通知、订阅、其他分成四栏。", func() {
				on := !a.settings.OneInbox
				if ui.Switch(c, &on).Label("收件箱分类").Changed() {
					a.settings.OneInbox = !on
					a.saveSettings()
					a.reload()
				}
			})
			notifyDetail := "只通知「重要」里的新邮件。"
			if a.settings.OneInbox {
				notifyDetail = ""
			}
			kit.SettingRow(c.Key("notify"), "新邮件通知", notifyDetail, func() {
				on := !a.settings.Quiet
				if ui.Switch(c, &on).Label("新邮件通知").Changed() {
					a.settings.Quiet = !on
					a.saveSettings()
				}
			})
			kit.SettingRow(c.Key("remote"), "自动显示远程图片", "图片从发件人的服务器取，对方会知道你读了信。", func() {
				on := !a.settings.AskRemote
				if ui.Switch(c, &on).Label("自动显示远程图片").Changed() {
					a.settings.AskRemote = !on
					a.saveSettings()
				}
			})
			undo := max(slices.Index(undoChoices, int(a.undoSend()/time.Second)), 0)
			kit.SettingRow(c.Key("undo"), "撤销发送时间", "", func() {
				if kit.Segmented(c, "undo", &undo, "5 秒", "10 秒", "20 秒", "30 秒").Changed() {
					a.settings.UndoSend = undoChoices[undo]
					a.saveSettings()
				}
			})
			kit.SettingRow(c.Key("login"), "开机启动", "在"+trayPlace()+"里启动，不打开窗口。", func() {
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
				switch {
				case acc.Kind != config.KindIMAP:
					detail = kindName(acc.Kind)
				case acc.SMTP.Host != "":
					detail += " · SMTP " + discover.Label(acc.SMTP)
				default:
					detail += " · 还没有发信服务器"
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
						if ui.ColorWell(c.Key("color"), &color).Label("账户颜色").Tooltip("在「所有收件箱」里标出这个账户的邮件").Changed() {
							a.setAccountColor(id, color)
						}
					}
					if kit.Button(c.Key("identities"), "发件身份…").Clicked() {
						a.editIdentities(acc)
					}
					if kit.Button(c.Key("signature"), "签名…").Clicked() {
						a.editSignature(acc)
					}
					switch {
					case acc.Kind == config.KindIMAP:
						if kit.Button(c.Key("servers"), "服务器设置…").Clicked() {
							a.editServers(acc)
						}
					case failed || a.signing == id:
						if kit.Button(c.Key("signin"), "重新登录").Disabled(a.signing != "").Clicked() {
							a.signIn(acc.Kind, id)
						}
					}
					kit.Button(c.Key("remove"), "移除").OnClick(func() { a.removeAccount(id) })
				})
			}
			kit.SettingRow(c.Key("add"), "添加账户", "", func() {
				if kit.Button(c, "添加…").Clicked() {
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
		a.notice = "没能保存：" + err.Error()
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
				ui.Text(c, "发件身份").FontSize(20).FontWeight(600)
				kit.Muted(c, f.email)
			})
			ui.Field(c, "显示名称", func() {
				ui.TextInput(c.Key("name"), &f.name).AutoFocus().Placeholder("收件人看到的名字").Label("显示名称")
			})
			ui.Text(c, "别名").FontWeight(600)
			kit.Muted(c, "要先在邮件服务商那里设置好，比如 Gmail 的“用这个地址发送邮件”。")
			for i := range f.aliases {
				ui.Row(c.Key(i)).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c.Key("alias-name"), &f.aliases[i].Name).Placeholder("名字").Label("别名的名字").Width(150)
					ui.TextInput(c.Key("alias-email"), &f.aliases[i].Email).Placeholder("地址").Label("别名的地址").Grow(1)
					if kit.IconButton(c, "remove", iconClose, "移除这个别名", "").Clicked() {
						f.aliases = slices.Delete(slices.Clone(f.aliases), i, i+1)
					}
				})
			}
			if kit.Button(c.Key("add-alias"), "添加别名").AlignSelf(ui.Start).Clicked() {
				f.aliases = append(f.aliases, config.Identity{Name: f.name})
			}
			if f.err != "" {
				ui.Text(c, f.err).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if kit.Button(c, "取消").Clicked() {
					f.open = false
				}
				if ui.PrimaryButton(c, "保存").Clicked() {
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
			f.err = "“" + id.Email + "”不是邮件地址。"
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
		f.err = "没能保存：" + err.Error()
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
				ui.Text(c, "签名").FontSize(20).FontWeight(600)
				kit.Muted(c, f.label)
			})
			formatToolbar(c, f.doc, &f.bar, &f.body, nil)
			richtext.Editor(c.Key("signature"), f.doc, richtext.EditorOptions{
				Label: "签名", Placeholder: "姓名、职位、电话…",
				OnLinkCommand: func() { f.bar.openLink(f.doc) },
			}).FillWidth().Height(180).Bind(&f.body)
			if f.err != "" {
				ui.Text(c, f.err).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if kit.Button(c, "取消").Clicked() {
					f.open = false
				}
				if ui.PrimaryButton(c, "保存").Clicked() {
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
		f.err = "没能保存：" + err.Error()
		return
	}
	f.open = false
}

// trayPlace names where Fumi keeps running with no window open.
func trayPlace() string {
	if runtime.GOOS == "darwin" {
		return "菜单栏"
	}
	return "托盘"
}
