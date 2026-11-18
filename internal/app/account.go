package app

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/discover"
	"github.com/Bush2021/fumi/internal/imapsync"
)

var securityNames = []string{"SSL/TLS", "STARTTLS", "不加密"}

var securities = map[string]config.Security{"SSL/TLS": config.TLS, "STARTTLS": config.StartTLS, "不加密": config.Plain}

// accountForm is the dialog that adds an account.
type accountForm struct {
	open                  bool
	email, password, name string
	host, port, security  string
	username              string
	server                bool // the server's fields show
	busy                  bool
	step                  string // what busy is doing
	err                   string
	cancel                func() // stops a sign-in in the browser
}

func (f *accountForm) start() {
	*f = accountForm{open: true, port: "993", security: securityNames[0]}
}

func (a *App) accountDialog(c *ui.Context) {
	f := &a.form
	t := c.Theme()
	ui.Modal(c, &f.open, func() {
		ui.Column(c).Width(440).Gap(16).Children(func() {
			ui.Text(c, "添加账户").FontSize(20).FontWeight(600)
			ui.Row(c).Gap(8).Children(func() {
				for _, k := range []struct{ kind, label, missing string }{
					{config.KindGmail, "用 Google 登录", "先在设置的「Gmail 和 Microsoft 登录」里填写 Google 客户端 ID。"},
					{config.KindGraph, "用 Microsoft 登录", "先在设置的「Gmail 和 Microsoft 登录」里填写 Microsoft 客户端 ID。"},
				} {
					btn := ui.Button(c.Key("signin-"+k.kind), k.label).Grow(1).Disabled(f.busy || !a.provider(k.kind).Configured())
					if !a.provider(k.kind).Configured() {
						btn.Tooltip(k.missing)
					}
					if btn.Clicked() {
						a.signIn(k.kind, "")
					}
				}
			})
			kit.Muted(c, "其他邮箱用 IMAP：")
			ui.Column(c).Gap(12).Children(func() {
				ui.Field(c, "邮箱地址", func() {
					ui.TextInput(c.Key("email"), &f.email).AutoFocus().Placeholder("you@example.com").Disabled(f.busy)
				})
				ui.Field(c, "密码", func() {
					ui.TextInput(c.Key("password"), &f.password).Password().Disabled(f.busy)
				}).Description("存在 Windows 凭据管理器里，不会写进文件。")
				ui.Field(c, "你的名字", func() {
					ui.TextInput(c.Key("name"), &f.name).Placeholder("发信时显示").Disabled(f.busy)
				})
				ui.Collapsible(c, "服务器设置", &f.server, func() {
					ui.Column(c).Gap(12).Padding(8, 0, 0).Children(func() {
						ui.Field(c, "IMAP 服务器", func() {
							ui.TextInput(c.Key("host"), &f.host).Placeholder("自动查找").Disabled(f.busy)
						})
						ui.Row(c).Gap(12).Children(func() {
							ui.Field(c, "端口", func() { ui.TextInput(c.Key("port"), &f.port).Width(90).Disabled(f.busy) })
							ui.Field(c, "加密", func() {
								if ui.Select(c.Key("security"), &f.security, securityNames).Disabled(f.busy).Changed() {
									switch f.security {
									case "SSL/TLS":
										f.port = "993"
									default:
										f.port = "143"
									}
								}
							}).Grow(1)
						})
						ui.Field(c, "用户名", func() {
							ui.TextInput(c.Key("username"), &f.username).Placeholder("与邮箱地址相同").Disabled(f.busy)
						})
					})
				})
			})
			if f.err != "" {
				ui.Text(c, f.err).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if f.busy {
					ui.Spinner(c)
					ui.Text(c, f.step).TextColor(t.TextMuted).Grow(1)
				}
				if ui.Button(c, "取消").Clicked() {
					if f.cancel != nil {
						f.cancel()
					}
					f.open = false
				}
				add := ui.PrimaryButton(c, "添加").Disabled(f.busy || !strings.Contains(f.email, "@") || f.password == "")
				if add.Clicked() || (c.Shortcut(0, ui.KeyEnter) && !f.busy && f.password != "") {
					a.addAccount()
				}
			})
		})
	})
}

// addAccount finds the server when the form leaves it blank, signs in to
// check what the form says, and keeps the account.
func (a *App) addAccount() {
	f := &a.form
	f.busy, f.err, f.step = true, "", "正在登录"
	if strings.TrimSpace(f.host) == "" {
		f.step = "正在查找服务器"
	}
	form := *f
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		email := strings.TrimSpace(form.email)
		server := config.Server{Host: strings.TrimSpace(form.host), Security: securities[form.security]}
		server.Port, _ = strconv.Atoi(strings.TrimSpace(form.port))
		if server.Host == "" {
			found, err := discover.IMAP(ctx, email, a.http)
			if err != nil {
				a.update(func() {
					f.busy, f.server = false, true
					f.err = "没有找到这个地址的 IMAP 服务器，请在“服务器设置”里填写。"
				})
				return
			}
			server = found
			a.update(func() {
				f.host, f.port, f.step = server.Host, strconv.Itoa(server.Port), "正在登录"
				for name, s := range securities {
					if s == server.Security {
						f.security = name
					}
				}
			})
		}
		if server.Port == 0 {
			server.Port = 993
		}
		username := strings.TrimSpace(form.username)
		if username == "" {
			username = email
		}
		err := imapsync.Test(ctx, server, username, form.password)
		a.update(func() {
			f.busy = false
			if err != nil {
				f.server = true
				if errors.Is(err, backend.ErrAuth) {
					f.err = "服务器拒绝了用户名或密码。有的邮箱要用专门的应用密码登录。"
				} else {
					f.err = "连不上 " + discover.Label(server) + "：" + errorText(err)
				}
				return
			}
			acc := a.accounts.Add(config.Account{Name: strings.TrimSpace(form.name), Email: email, Username: username, IMAP: server})
			if err := mygo.Secrets.Set(acc.SecretKey(), []byte(form.password)); err != nil {
				a.accounts.Remove(acc.ID)
				f.err = "密码没能存进凭据管理器：" + err.Error()
				return
			}
			if err := a.accounts.Save(); err != nil {
				a.accounts.Remove(acc.ID)
				mygo.Secrets.Delete(acc.SecretKey())
				f.err = "账户没能保存：" + err.Error()
				return
			}
			f.open = false
			a.startEngine(acc)
			a.findSMTP(acc)
			a.nav = ""
			a.reload()
		})
	}()
}

// removeAccount forgets an account: its password, its cache and its place
// in accounts.json. Its mail stays on the server.
func (a *App) removeAccount(id string) {
	if r, ok := a.engines[id]; ok {
		r.cancel()
		delete(a.engines, id)
	}
	var key string
	for _, acc := range a.accounts.List {
		if acc.ID == id {
			key = acc.SecretKey()
		}
	}
	a.accounts.Remove(id)
	if err := a.accounts.Save(); err != nil {
		a.notice = "账户没能移除：" + err.Error()
		return
	}
	if key != "" {
		mygo.Secrets.Delete(key)
	}
	delete(a.boxes, id)
	if a.list.account == id {
		a.list.show(listSource{})
		a.reader.close()
	}
	if a.list.unified && len(a.reader.msgs) > 0 && a.reader.msgs[0].Account == id {
		a.reader.close()
	}
	go a.store.RemoveAccount(id)
}
