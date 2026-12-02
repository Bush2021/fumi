package app

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/discover"
	"github.com/Bush2021/fumi/internal/imapsync"
	"github.com/Bush2021/fumi/internal/mailout"
)

var securityNames = []string{"SSL/TLS", "STARTTLS", "不加密"}

var securities = map[string]config.Security{"SSL/TLS": config.TLS, "STARTTLS": config.StartTLS, "不加密": config.Plain}

// protocol is what the fields of a server need to know of what it serves.
type protocol struct {
	name      string
	tls, rest int // the usual ports, with SSL/TLS and without
}

var (
	imapProtocol = protocol{"IMAP", 993, 143}
	smtpProtocol = protocol{"SMTP", 465, 587}
)

func (p protocol) port(security string) string {
	if security == "SSL/TLS" {
		return strconv.Itoa(p.tls)
	}
	return strconv.Itoa(p.rest)
}

// serverFields are the inputs of a server in a form.
type serverFields struct {
	host, port, security string
}

func newServerFields(s config.Server, p protocol) serverFields {
	f := serverFields{host: s.Host, port: p.port(securityNames[0]), security: securityNames[0]}
	if s.Host == "" {
		return f
	}
	if s.Port != 0 {
		f.port = strconv.Itoa(s.Port)
	}
	for name, sec := range securities {
		if sec == s.Security {
			f.security = name
		}
	}
	return f
}

func (f *serverFields) set(s config.Server, p protocol) { *f = newServerFields(s, p) }

func (f serverFields) blank() bool { return strings.TrimSpace(f.host) == "" }

// server reads the fields. A blank port is the usual one.
func (f serverFields) server(p protocol) (config.Server, error) {
	s := config.Server{Host: strings.TrimSpace(f.host), Security: securities[f.security]}
	port := strings.TrimSpace(f.port)
	if port == "" {
		port = p.port(f.security)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return s, errors.New(p.name + " 端口要填 1 到 65535 之间的数字。")
	}
	s.Port = n
	return s, nil
}

// serverInputs shows the fields of a server. The keys of IMAP's have no
// prefix, as scripts that drive the add-account dialog know them.
func serverInputs(c *ui.Context, p protocol, f *serverFields, placeholder string, busy bool) {
	key := ""
	if p != imapProtocol {
		key = strings.ToLower(p.name) + "-"
	}
	ui.Row(c).Gap(8).Children(func() {
		ui.Field(c, p.name+" 服务器", func() {
			ui.TextInput(c.Key(key+"host"), &f.host).Placeholder(placeholder).Disabled(busy)
		}).Grow(1)
		ui.Field(c, "端口", func() { ui.TextInput(c.Key(key+"port"), &f.port).Width(64).Disabled(busy) })
		ui.Field(c, "加密", func() {
			if ui.Select(c.Key(key+"security"), &f.security, securityNames).Width(120).Disabled(busy).Changed() {
				f.port = p.port(f.security)
			}
		})
	})
}

// testServers signs in to an account's servers; smtp may be blank.
func testServers(ctx context.Context, imap, smtp config.Server, username, password string) error {
	if err := imapsync.Test(ctx, imap, username, password); err != nil {
		if errors.Is(err, backend.ErrAuth) {
			return errors.New("IMAP 服务器拒绝了用户名或密码。有的邮箱要用专门的应用密码登录。")
		}
		return errors.New("连不上 " + discover.Label(imap) + "：" + errorText(err))
	}
	if smtp.Host == "" {
		return nil
	}
	if err := mailout.Test(ctx, smtp, username, password); err != nil {
		if errors.Is(err, mailout.ErrAuth) {
			return errors.New("SMTP 服务器拒绝了用户名或密码。")
		}
		return errors.New("连不上发信服务器 " + discover.Label(smtp) + "：" + errorText(err))
	}
	return nil
}

// accountForm is the dialog that adds an account.
type accountForm struct {
	open                  bool
	email, password, name string
	imap, smtp            serverFields
	username              string
	server                bool // the server's fields show
	busy                  bool
	step                  string // what busy is doing
	err                   string
	cancel                func() // stops a sign-in in the browser
}

func (f *accountForm) start() {
	*f = accountForm{open: true, imap: newServerFields(config.Server{}, imapProtocol), smtp: newServerFields(config.Server{}, smtpProtocol)}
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
					btn := kit.Button(c.Key("signin-"+k.kind), k.label).Grow(1).Disabled(f.busy || !a.provider(k.kind).Configured())
					if !a.provider(k.kind).Configured() {
						btn.Tooltip(k.missing)
					}
					if btn.Clicked() {
						a.signIn(k.kind, "")
					}
				}
			})
			ui.Column(c).Gap(12).Children(func() {
				ui.Field(c, "邮箱地址", func() {
					ui.TextInput(c.Key("email"), &f.email).AutoFocus().Placeholder("you@example.com").Disabled(f.busy)
				})
				ui.Field(c, "密码", func() {
					ui.TextInput(c.Key("password"), &f.password).Password().Disabled(f.busy)
				})
				ui.Field(c, "你的名字", func() {
					ui.TextInput(c.Key("name"), &f.name).Placeholder("发信时显示").Disabled(f.busy)
				})
				ui.Collapsible(c, "服务器设置", &f.server, func() {
					ui.Column(c).Gap(12).Padding(8, 0, 0).Children(func() {
						serverInputs(c, imapProtocol, &f.imap, "自动查找", f.busy)
						serverInputs(c, smtpProtocol, &f.smtp, "自动查找", f.busy)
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
				if kit.Button(c, "取消").Clicked() {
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

// addAccount finds the IMAP server when the form leaves it blank, signs in
// to check what the form says, and keeps the account. A blank SMTP server
// is looked for after.
func (a *App) addAccount() {
	f := &a.form
	server, err := f.imap.server(imapProtocol)
	var smtp config.Server
	if err == nil && !f.smtp.blank() {
		smtp, err = f.smtp.server(smtpProtocol)
	}
	if err != nil {
		f.err = err.Error()
		return
	}
	f.busy, f.err, f.step = true, "", "正在登录"
	if server.Host == "" {
		f.step = "正在查找服务器"
	}
	form := *f
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		email := strings.TrimSpace(form.email)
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
				f.imap.set(server, imapProtocol)
				f.step = "正在登录"
			})
		}
		username := strings.TrimSpace(form.username)
		if username == "" {
			username = email
		}
		err := testServers(ctx, server, smtp, username, form.password)
		a.update(func() {
			f.busy = false
			if err != nil {
				f.server = true
				f.err = err.Error()
				return
			}
			acc := a.accounts.Add(config.Account{Name: strings.TrimSpace(form.name), Email: email, Username: username, IMAP: server, SMTP: smtp})
			if err := a.secrets.Set(acc.SecretKey(), []byte(form.password)); err != nil {
				a.accounts.Remove(acc.ID)
				f.err = "密码没能保存：" + err.Error()
				return
			}
			if err := a.accounts.Save(); err != nil {
				a.accounts.Remove(acc.ID)
				a.secrets.Delete(acc.SecretKey())
				f.err = "账户没能保存：" + err.Error()
				return
			}
			f.open = false
			a.startEngine(acc)
			if smtp.Host == "" {
				a.findSMTP(acc)
			}
			a.nav = ""
			a.reload()
		})
	}()
}

// serverForm is the dialog that changes where an IMAP account connects and
// how it signs in.
type serverForm struct {
	open               bool
	account, label     string
	imap, smtp         serverFields
	username, password string // a blank password keeps the one kept
	caldav             string
	busy               bool
	err                string
}

func (a *App) editServers(acc config.Account) {
	a.servers = serverForm{open: true, account: acc.ID, label: acc.Label(), username: acc.Username, caldav: acc.CalDAV,
		imap: newServerFields(acc.IMAP, imapProtocol), smtp: newServerFields(acc.SMTP, smtpProtocol)}
}

func (a *App) serverDialog(c *ui.Context) {
	f := &a.servers
	if !f.open {
		return
	}
	t := c.Theme()
	ui.Modal(c, &f.open, func() {
		ui.Column(c).Width(440).Gap(16).Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, "服务器设置").FontSize(20).FontWeight(600)
				kit.Muted(c, f.label)
			})
			ui.Column(c).Gap(12).Children(func() {
				serverInputs(c, imapProtocol, &f.imap, "imap.example.com", f.busy)
				serverInputs(c, smtpProtocol, &f.smtp, "自动查找", f.busy)
				ui.Field(c, "日历服务器", func() {
					ui.TextInput(c.Key("caldav"), &f.caldav).Placeholder("自动查找").Disabled(f.busy)
				})
				ui.Field(c, "用户名", func() {
					ui.TextInput(c.Key("username"), &f.username).Placeholder("与邮箱地址相同").Disabled(f.busy)
				})
				ui.Field(c, "密码", func() {
					ui.TextInput(c.Key("password"), &f.password).Password().Placeholder("不改就留空").Disabled(f.busy)
				})
			})
			if f.err != "" {
				ui.Text(c, f.err).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if f.busy {
					ui.Spinner(c)
				}
				if kit.Button(c, "取消").Clicked() {
					f.open = false
				}
				if ui.PrimaryButton(c, "保存").Disabled(f.busy || f.imap.blank()).Clicked() {
					a.saveServers()
				}
			})
		})
	})
}

// saveServers signs in to the servers the dialog names, keeps them, and
// starts the account's engine again when how it connects changed.
func (a *App) saveServers() {
	f := &a.servers
	acc, ok := a.account(f.account)
	if !ok {
		f.open = false
		return
	}
	imap, err := f.imap.server(imapProtocol)
	var smtp config.Server
	if err == nil && !f.smtp.blank() {
		smtp, err = f.smtp.server(smtpProtocol)
	}
	if err != nil {
		f.err = err.Error()
		return
	}
	caldav := strings.TrimSpace(f.caldav)
	if u, err := url.Parse(caldav); caldav != "" && (err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http")) {
		f.err = "日历服务器要填完整的地址，例如 https://dav.example.com/。"
		return
	}
	username := strings.TrimSpace(f.username)
	if username == "" {
		username = acc.Email
	}
	password := f.password
	f.busy, f.err = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		pw := password
		var err error
		if pw == "" {
			var b []byte
			if b, err = a.secrets.Get(acc.SecretKey()); err != nil {
				err = errors.New("没能读出保存的密码，请重新填写：" + err.Error())
			}
			pw = string(b)
		}
		if err == nil {
			err = testServers(ctx, imap, smtp, username, pw)
		}
		a.update(func() {
			f.busy = false
			if err != nil {
				f.err = err.Error()
				return
			}
			i := slices.IndexFunc(a.accounts.List, func(x config.Account) bool { return x.ID == acc.ID })
			if i < 0 {
				f.open = false
				return
			}
			old := a.accounts.List[i]
			a.accounts.List[i].IMAP, a.accounts.List[i].SMTP, a.accounts.List[i].Username = imap, smtp, username
			a.accounts.List[i].CalDAV = caldav
			if err := a.accounts.Save(); err != nil {
				a.accounts.List[i] = old
				f.err = "没能保存：" + err.Error()
				return
			}
			if password != "" {
				if err := a.secrets.Set(acc.SecretKey(), []byte(password)); err != nil {
					f.err = "密码没能保存：" + err.Error()
					return
				}
			}
			f.open = false
			cur := a.accounts.List[i]
			if cur.IMAP != old.IMAP || cur.Username != old.Username || password != "" {
				if r, ok := a.engines[cur.ID]; ok {
					r.cancel()
				}
				a.startEngine(cur)
			} else if cur.CalDAV != old.CalDAV {
				a.startCalendar(cur)
			}
			if smtp.Host == "" {
				a.findSMTP(cur)
			} else {
				a.kickSender()
			}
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
		a.secrets.Delete(key)
	}
	a.forgetCalendars(id)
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
