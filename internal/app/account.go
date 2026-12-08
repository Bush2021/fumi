package app

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/discover"
	"github.com/Bush2021/fumi/internal/imapsync"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/locales"
)

// securityNames are the choices of a server's encryption, as a form keeps
// them; securityLabel names them for the user.
var securityNames = []string{"SSL/TLS", "STARTTLS", "none"}

var securities = map[string]config.Security{"SSL/TLS": config.TLS, "STARTTLS": config.StartTLS, "none": config.Plain}

func securityLabel(name string) string {
	if securities[name] == config.Plain {
		return locales.AccountNoEncryption()
	}
	return name
}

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
	host, port, security *ui.Signal[string]
}

func newServerFields(sv config.Server, p protocol) serverFields {
	f := serverFields{host: ui.NewSignal(""), port: ui.NewSignal(""), security: ui.NewSignal("")}
	f.set(sv, p)
	return f
}

// set shows a server in the fields.
func (f serverFields) set(sv config.Server, p protocol) {
	host, port, security := sv.Host, p.port(securityNames[0]), securityNames[0]
	if sv.Host != "" {
		if sv.Port != 0 {
			port = strconv.Itoa(sv.Port)
		}
		for name, sec := range securities {
			if sec == sv.Security {
				security = name
			}
		}
	}
	f.host.Set(host)
	f.port.Set(port)
	f.security.Set(security)
}

func (f serverFields) blank() bool { return strings.TrimSpace(f.host.Peek()) == "" }

// server reads the fields. A blank port is the usual one.
func (f serverFields) server(p protocol) (config.Server, error) {
	security := f.security.Peek()
	sv := config.Server{Host: strings.TrimSpace(f.host.Peek()), Security: securities[security]}
	port := strings.TrimSpace(f.port.Peek())
	if port == "" {
		port = p.port(security)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return sv, errors.New(locales.AccountPortInvalid(p.name))
	}
	sv.Port = n
	return sv, nil
}

// serverInputs shows the fields of a server. The keys of IMAP's have no
// prefix, as scripts that drive the add-account dialog know them.
func serverInputs(p protocol, f serverFields, placeholder string, busy *ui.Signal[bool]) {
	key := ""
	if p != imapProtocol {
		key = strings.ToLower(p.name) + "-"
	}
	ui.Row().Style(s.Gap(8)).Children(func() {
		ui.Field(locales.AccountServer(p.name), func() {
			ui.TextInput(f.host).Placeholder(placeholder).Key(key + "host").Disabled(busy)
		}).Style(s.Grow(1))
		ui.Field(locales.AccountPort(), func() {
			ui.TextInput(f.port).Key(key + "port").Style(s.Width(64)).Disabled(busy)
		})
		ui.Field(locales.AccountSecurity(), func() {
			labels := make([]string, len(securityNames))
			for i, name := range securityNames {
				labels[i] = securityLabel(name)
			}
			label := ui.NewSignal("")
			ui.Watch(f.security.Get, func(sec, _ string) { label.Set(securityLabel(sec)) })
			kit.Select(label, labels, func() {
				sec := securityNames[max(slices.Index(labels, label.Peek()), 0)]
				f.security.Set(sec)
				f.port.Set(p.port(sec))
			}).Key(key + "security").Style(s.Width(120)).Disabled(busy)
		})
	})
}

// testServers signs in to an account's servers; smtp may be blank.
func testServers(ctx context.Context, imap, smtp config.Server, username, password string) error {
	if err := imapsync.Test(ctx, imap, username, password); err != nil {
		if errors.Is(err, backend.ErrAuth) {
			return errors.New(locales.AccountImapAuthFailed())
		}
		return errors.New(locales.AccountCantConnect(discover.Label(imap), errorText(err)))
	}
	if smtp.Host == "" {
		return nil
	}
	if err := mailout.Test(ctx, smtp, username, password); err != nil {
		if errors.Is(err, mailout.ErrAuth) {
			return errors.New(locales.AccountSmtpAuthFailed())
		}
		return errors.New(locales.AccountCantConnectSmtp(discover.Label(smtp), errorText(err)))
	}
	return nil
}

// accountForm is the dialog that adds an account.
type accountForm struct {
	open                  *ui.Signal[bool]
	email, password, name *ui.Signal[string]
	imap, smtp            serverFields
	username              *ui.Signal[string]
	server                *ui.Signal[bool] // the server's fields show
	busy                  *ui.Signal[bool]
	step                  *ui.Signal[string] // what busy is doing
	err                   *ui.Signal[string]
	cancel                func() // stops a sign-in in the browser
}

func (f *accountForm) init() {
	if f.open != nil {
		return
	}
	f.open, f.server, f.busy = ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false)
	f.email, f.password, f.name, f.username = ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	f.step, f.err = ui.NewSignal(""), ui.NewSignal("")
	f.imap, f.smtp = newServerFields(config.Server{}, imapProtocol), newServerFields(config.Server{}, smtpProtocol)
}

func (f *accountForm) start() {
	f.init()
	for _, sig := range []*ui.Signal[string]{f.email, f.password, f.name, f.username, f.step, f.err} {
		sig.Set("")
	}
	f.imap.set(config.Server{}, imapProtocol)
	f.smtp.set(config.Server{}, smtpProtocol)
	f.server.Set(false)
	f.busy.Set(false)
	f.cancel = nil
	f.open.Set(true)
}

var (
	dialogTitle = s.Of(s.FontSize(20), s.FontWeight(600))
	mutedGrow   = s.Of(s.TextColor(s.Palette.TextMuted), s.Grow(1))
)

// formError shows a dialog's error while it has one.
func formError(err *ui.Signal[string]) {
	ui.Show(func() bool { return err.Get() != "" }, func() {
		ui.Text(err).Style(s.TextColor(s.Palette.Danger)).Selectable()
	})
}

func (a *App) accountDialog() {
	f := &a.form
	f.init()
	ui.Dialog(f.open, func(ui.Element) {
		ui.Column().Style(s.Width(440), s.Gap(16)).Children(func() {
			ui.Text(locales.AccountAdd()).Style(dialogTitle)
			ui.Row().Style(s.Gap(8)).Children(func() {
				for _, k := range []struct{ kind, label, missing string }{
					{config.KindGmail, locales.AccountSignInGoogle(), locales.AccountNoClientID("Google")},
					{config.KindGraph, locales.AccountSignInMicrosoft(), locales.AccountNoClientID("Microsoft")},
				} {
					btn := kit.Button(k.label).Key("signin-" + k.kind).Style(s.Grow(1)).
						Disabled(func() bool { return f.busy.Get() || !a.provider(k.kind).Configured() })
					// The dialog is made as it opens, and Settings cannot change while it shows.
					if !a.provider(k.kind).Configured() {
						btn.Tooltip(k.missing)
					}
					btn.OnClick(func() { a.signIn(k.kind, "") })
				}
			})
			ui.Column().Style(s.Gap(12)).Children(func() {
				ui.Field(locales.AccountEmail(), func() {
					ui.TextInput(f.email).Placeholder("you@example.com").Key("email").AutoFocus().Disabled(f.busy)
				})
				ui.Field(locales.AccountPassword(), func() {
					ui.TextInput(f.password).Password(true).Key("password").Disabled(f.busy)
				})
				ui.Field(locales.AccountYourName(), func() {
					ui.TextInput(f.name).Placeholder(locales.AccountYourNameHint()).Key("name").Disabled(f.busy)
				})
				ui.Collapsible(locales.AccountServerSettings(), f.server, func() {
					ui.Column().Style(s.Gap(12), s.Padding(8, 0, 0)).Children(func() {
						serverInputs(imapProtocol, f.imap, locales.AccountAutomatic(), f.busy)
						serverInputs(smtpProtocol, f.smtp, locales.AccountAutomatic(), f.busy)
						ui.Field(locales.AccountUsername(), func() {
							ui.TextInput(f.username).Placeholder(locales.AccountUsernameHint()).Key("username").Disabled(f.busy)
						})
					})
				})
			})
			formError(f.err)
			ui.Row().Style(s.Gap(8), s.Justify(s.End), s.Align(s.Center)).Children(func() {
				ui.Show(f.busy, func() {
					ui.Spinner()
					ui.Text(f.step).Style(mutedGrow)
				})
				kit.Button(locales.Cancel()).OnClick(func() {
					if f.cancel != nil {
						f.cancel()
					}
					f.open.Set(false)
				})
				ui.PrimaryButton(locales.AccountAddButton()).
					Disabled(func() bool { return f.busy.Get() || !strings.Contains(f.email.Get(), "@") || f.password.Get() == "" }).
					OnClick(a.addAccount)
				ui.Shortcut(0, ui.KeyEnter, func() {
					if !f.busy.Peek() && f.password.Peek() != "" {
						a.addAccount()
					}
				})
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
		f.err.Set(err.Error())
		return
	}
	f.busy.Set(true)
	f.err.Set("")
	f.step.Set(locales.AccountSigningIn())
	if server.Host == "" {
		f.step.Set(locales.AccountFindingServer())
	}
	email, password, name, username := strings.TrimSpace(f.email.Peek()), f.password.Peek(), f.name.Peek(), strings.TrimSpace(f.username.Peek())
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if server.Host == "" {
			found, err := discover.IMAP(ctx, email, a.http)
			if err != nil {
				a.post(func() {
					f.busy.Set(false)
					f.server.Set(true)
					f.err.Set(locales.AccountNoImapServer())
				})
				return
			}
			server = found
			a.post(func() {
				f.imap.set(server, imapProtocol)
				f.step.Set(locales.AccountSigningIn())
			})
		}
		if username == "" {
			username = email
		}
		err := testServers(ctx, server, smtp, username, password)
		a.post(func() {
			f.busy.Set(false)
			if err != nil {
				f.server.Set(true)
				f.err.Set(err.Error())
				return
			}
			acc := a.accounts.Add(config.Account{Name: strings.TrimSpace(name), Email: email, Username: username, IMAP: server, SMTP: smtp})
			if err := a.secrets.Set(acc.SecretKey(), []byte(password)); err != nil {
				a.accounts.Remove(acc.ID)
				f.err.Set(locales.AccountPasswordNotSaved(err.Error()))
				return
			}
			if err := a.saveAccounts(); err != nil {
				a.accounts.Remove(acc.ID)
				a.secrets.Delete(acc.SecretKey())
				f.err.Set(locales.AccountNotSaved(err.Error()))
				return
			}
			f.open.Set(false)
			a.startEngine(acc)
			if smtp.Host == "" {
				a.findSMTP(acc)
			}
			a.nav.Set("")
			a.reload()
		})
	}()
}

// serverForm is the dialog that changes where an IMAP account connects and
// how it signs in.
type serverForm struct {
	open               *ui.Signal[bool]
	account, label     string
	imap, smtp         serverFields
	username, password *ui.Signal[string] // a blank password keeps the one kept
	caldav             *ui.Signal[string]
	busy               *ui.Signal[bool]
	err                *ui.Signal[string]
}

func (f *serverForm) init() {
	if f.open != nil {
		return
	}
	f.open, f.busy = ui.NewSignal(false), ui.NewSignal(false)
	f.username, f.password, f.caldav, f.err = ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	f.imap, f.smtp = newServerFields(config.Server{}, imapProtocol), newServerFields(config.Server{}, smtpProtocol)
}

func (a *App) editServers(acc config.Account) {
	f := &a.servers
	f.init()
	f.account, f.label = acc.ID, acc.Label()
	f.imap.set(acc.IMAP, imapProtocol)
	f.smtp.set(acc.SMTP, smtpProtocol)
	f.username.Set(acc.Username)
	f.password.Set("")
	f.caldav.Set(acc.CalDAV)
	f.busy.Set(false)
	f.err.Set("")
	f.open.Set(true)
}

func (a *App) serverDialog() {
	f := &a.servers
	f.init()
	ui.Dialog(f.open, func(ui.Element) {
		ui.Column().Style(s.Width(440), s.Gap(16)).Children(func() {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(locales.AccountServerSettings()).Style(dialogTitle)
				kit.Muted(f.label)
			})
			ui.Column().Style(s.Gap(12)).Children(func() {
				serverInputs(imapProtocol, f.imap, "imap.example.com", f.busy)
				serverInputs(smtpProtocol, f.smtp, locales.AccountAutomatic(), f.busy)
				ui.Field(locales.AccountCalendarServer(), func() {
					ui.TextInput(f.caldav).Placeholder(locales.AccountAutomatic()).Key("caldav").Disabled(f.busy)
				})
				ui.Field(locales.AccountUsername(), func() {
					ui.TextInput(f.username).Placeholder(locales.AccountUsernameHint()).Key("username").Disabled(f.busy)
				})
				ui.Field(locales.AccountPassword(), func() {
					ui.TextInput(f.password).Password(true).Placeholder(locales.AccountPasswordUnchanged()).Key("password").Disabled(f.busy)
				})
			})
			formError(f.err)
			ui.Row().Style(s.Gap(8), s.Justify(s.End), s.Align(s.Center)).Children(func() {
				ui.Show(f.busy, func() { ui.Spinner() })
				kit.Button(locales.Cancel()).OnClick(func() { f.open.Set(false) })
				ui.PrimaryButton(locales.Save()).
					Disabled(func() bool { return f.busy.Get() || strings.TrimSpace(f.imap.host.Get()) == "" }).
					OnClick(a.saveServers)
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
		f.open.Set(false)
		return
	}
	imap, err := f.imap.server(imapProtocol)
	var smtp config.Server
	if err == nil && !f.smtp.blank() {
		smtp, err = f.smtp.server(smtpProtocol)
	}
	if err != nil {
		f.err.Set(err.Error())
		return
	}
	caldav := strings.TrimSpace(f.caldav.Peek())
	if u, err := url.Parse(caldav); caldav != "" && (err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http")) {
		f.err.Set(locales.AccountCalendarServerInvalid())
		return
	}
	username := strings.TrimSpace(f.username.Peek())
	if username == "" {
		username = acc.Email
	}
	password := f.password.Peek()
	f.busy.Set(true)
	f.err.Set("")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		pw := password
		var err error
		if pw == "" {
			var b []byte
			if b, err = a.secrets.Get(acc.SecretKey()); err != nil {
				err = errors.New(locales.AccountPasswordNotRead(err.Error()))
			}
			pw = string(b)
		}
		if err == nil {
			err = testServers(ctx, imap, smtp, username, pw)
		}
		a.post(func() {
			f.busy.Set(false)
			if err != nil {
				f.err.Set(err.Error())
				return
			}
			i := slices.IndexFunc(a.accounts.List, func(x config.Account) bool { return x.ID == acc.ID })
			if i < 0 {
				f.open.Set(false)
				return
			}
			old := a.accounts.List[i]
			a.accounts.List[i].IMAP, a.accounts.List[i].SMTP, a.accounts.List[i].Username = imap, smtp, username
			a.accounts.List[i].CalDAV = caldav
			if err := a.saveAccounts(); err != nil {
				a.accounts.List[i] = old
				f.err.Set(locales.CouldNotSave(err.Error()))
				return
			}
			if password != "" {
				if err := a.secrets.Set(acc.SecretKey(), []byte(password)); err != nil {
					f.err.Set(locales.AccountPasswordNotSaved(err.Error()))
					return
				}
			}
			f.open.Set(false)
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
	if err := a.saveAccounts(); err != nil {
		a.fail(func() string { return locales.AccountNotRemoved(err.Error()) })
		return
	}
	if key != "" {
		a.secrets.Delete(key)
	}
	a.forgetCalendars(id)
	boxes := maps.Clone(a.boxes.Peek())
	delete(boxes, id)
	a.boxes.Set(boxes)
	src := a.list.src.Peek()
	if src.account == id {
		a.list.show(listSource{})
		a.reader.close()
	}
	if msgs := a.reader.msgs.Peek(); src.unified && len(msgs) > 0 && msgs[0].Account == id {
		a.reader.close()
	}
	go a.store.RemoveAccount(id)
}
