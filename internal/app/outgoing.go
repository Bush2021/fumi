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

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/discover"
	"github.com/Bush2021/fumi/internal/mailout"
)

const navOutbox = "outbox"

// outboxPage lists what is being sent, and why what failed did.
func (a *App) outboxPage(c *ui.Context) {
	t := c.Theme()
	kit.NarrowPage(c, func() {
		kit.Title(c, "发件箱")
		if len(a.outgoing) == 0 {
			kit.Empty(c, iconSend, "都发出去了", "", nil)
			return
		}
		kit.Panel(c, func() {
			for _, it := range a.outgoing {
				state := "正在发送"
				later := !it.Sent && time.Until(it.Due) > undoSend
				switch {
				case later:
					state = "定时：" + scheduleText(it.Due, time.Now())
				case it.Stuck:
					state = "没能发出：" + it.Err
				case it.Sent:
					state = "已发出，正在存入“已发送”"
				case it.Err != "":
					state = "稍后再试：" + it.Err
				}
				subject := it.Subject
				if subject == "" {
					subject = "（无主题）"
				}
				id := it.ID
				row := kit.SettingRow(c.Key(id), subject, "发给 "+strings.Join(it.Rcpt, "、")+" · "+state, func() {
					if it.Stuck && ui.Button(c.Key("retry"), "重试").Clicked() {
						it.Stuck, it.Err = false, ""
						a.outbox.Save(it)
						a.loadOutbox()
						a.kickSender()
					}
					if later && ui.Button(c.Key("now"), "立即发送").Clicked() {
						it.Due = time.Time{}
						a.outbox.Save(it)
						a.loadOutbox()
						a.kickSender()
					}
					if !it.Sent && ui.Button(c.Key("unsend"), "取消发送").Tooltip("放回草稿，可以接着改").Clicked() {
						a.unsend(id)
					}
				})
				if it.Stuck {
					row.TextColor(t.Danger)
				}
			}
		})
	})
}

// smtpForm is the dialog that sets the server an account sends through.
type smtpForm struct {
	open                 bool
	account              string
	host, port, security string
	busy                 bool
	err                  string
}

func (a *App) editSMTP(acc config.Account) {
	f := smtpForm{open: true, account: acc.ID, host: acc.SMTP.Host, port: "465", security: securityNames[0]}
	if acc.SMTP.Port != 0 {
		f.port = strconv.Itoa(acc.SMTP.Port)
	}
	for name, s := range securities {
		if acc.SMTP.Host != "" && s == acc.SMTP.Security {
			f.security = name
		}
	}
	a.smtpForm = f
}

func (a *App) smtpDialog(c *ui.Context) {
	f := &a.smtpForm
	if !f.open {
		return
	}
	t := c.Theme()
	ui.Modal(c, &f.open, func() {
		ui.Column(c).Width(420).Gap(16).Children(func() {
			ui.Text(c, "发信服务器").FontSize(20).FontWeight(600)
			ui.Field(c, "SMTP 服务器", func() {
				ui.TextInput(c.Key("smtp-host"), &f.host).AutoFocus().Placeholder("smtp.example.com").Disabled(f.busy)
			})
			ui.Row(c).Gap(12).Children(func() {
				ui.Field(c, "端口", func() { ui.TextInput(c.Key("smtp-port"), &f.port).Width(90).Disabled(f.busy) })
				ui.Field(c, "加密", func() {
					if ui.Select(c.Key("smtp-security"), &f.security, securityNames).Disabled(f.busy).Changed() {
						switch f.security {
						case "SSL/TLS":
							f.port = "465"
						default:
							f.port = "587"
						}
					}
				}).Grow(1)
			})
			kit.Muted(c, "用这个账户的用户名和密码登录。")
			if f.err != "" {
				ui.Text(c, f.err).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if f.busy {
					ui.Spinner(c)
				}
				if ui.Button(c, "取消").Clicked() {
					f.open = false
				}
				if ui.PrimaryButton(c, "保存").Disabled(f.busy || strings.TrimSpace(f.host) == "").Clicked() {
					a.saveSMTP()
				}
			})
		})
	})
}

// saveSMTP signs in to the server the dialog names, and keeps it.
func (a *App) saveSMTP() {
	f := &a.smtpForm
	acc, ok := a.account(f.account)
	if !ok {
		f.open = false
		return
	}
	s := config.Server{Host: strings.TrimSpace(f.host), Security: securities[f.security]}
	s.Port, _ = strconv.Atoi(strings.TrimSpace(f.port))
	f.busy, f.err = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		pw, err := mygo.Secrets.Get(acc.SecretKey())
		if err == nil {
			err = mailout.Test(ctx, s, acc.Username, string(pw))
		}
		a.update(func() {
			f.busy = false
			if err != nil {
				if errors.Is(err, mailout.ErrAuth) {
					f.err = "服务器拒绝了用户名或密码。"
				} else {
					f.err = "连不上 " + discover.Label(s) + "：" + errorText(err)
				}
				return
			}
			for i := range a.accounts.List {
				if a.accounts.List[i].ID == acc.ID {
					a.accounts.List[i].SMTP = s
				}
			}
			if err := a.accounts.Save(); err != nil {
				f.err = "没能保存：" + err.Error()
				return
			}
			f.open = false
			a.kickSender()
		})
	}()
}
