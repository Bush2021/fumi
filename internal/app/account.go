package app

import (
	"context"
	"errors"
	"log"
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
	host, port, security := fieldsOf(sv, p)
	return serverFields{host: ui.NewSignal(host), port: ui.NewSignal(port), security: ui.NewSignal(security)}
}

// set shows a server in the fields.
func (f serverFields) set(sv config.Server, p protocol) {
	host, port, security := fieldsOf(sv, p)
	f.host.Set(host)
	f.port.Set(port)
	f.security.Set(security)
}

// fieldsOf is what the fields of a server show.
func fieldsOf(sv config.Server, p protocol) (host, port, security string) {
	host, port, security = sv.Host, p.port(securityNames[0]), securityNames[0]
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
	return host, port, security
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
			ui.TextInput(f.host).Keyboard(ui.KeyboardURL).Placeholder(placeholder).Key(key + "host").Disabled(busy)
		}).Style(s.Grow(1))
		ui.Field(locales.AccountPort(), func() {
			ui.TextInput(f.port).Keyboard(ui.KeyboardNumber).Key(key + "port").Style(s.Width(64)).Disabled(busy)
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

// accountForm is the dialog that adds an account. It asks for the
// provider first, then for what that provider signs in with.
type accountForm struct {
	open                  *ui.Signal[bool]
	pick                  *ui.Signal[string] // the provider chosen, "" while choosing
	email, password, name *ui.Signal[string]
	imap, smtp            serverFields
	username              *ui.Signal[string]
	server                *ui.Signal[bool] // the server's fields show
	clientID, secret      *ui.Signal[string]
	browser               *ui.Signal[bool] // Gmail's client fields show
	busy                  *ui.Signal[bool]
	step                  *ui.Signal[string] // what busy is doing
	err                   *ui.Signal[string]
	cancel                func()
	// gen changes whenever the dialog stops what it was doing, so that a
	// sign-in or a check of the servers finishing late adds nothing.
	gen int
}

// The providers the add-account dialog offers.
const (
	pickGoogle    = "google"
	pickMicrosoft = "microsoft"
	pickOther     = "other"
)

// Gmail's servers, for an account added with an app password.
var (
	gmailIMAP = config.Server{Host: "imap.gmail.com", Port: 993, Security: config.TLS}
	gmailSMTP = config.Server{Host: "smtp.gmail.com", Port: 465, Security: config.TLS}
)

func (f *accountForm) init() {
	if f.open != nil {
		return
	}
	f.open, f.server, f.browser, f.busy = ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false)
	f.pick, f.email, f.password, f.name, f.username = ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	f.clientID, f.secret = ui.NewSignal(""), ui.NewSignal("")
	f.step, f.err = ui.NewSignal(""), ui.NewSignal("")
	f.imap, f.smtp = newServerFields(config.Server{}, imapProtocol), newServerFields(config.Server{}, smtpProtocol)
}

func (f *accountForm) start() {
	f.init()
	f.stop()
	for _, sig := range []*ui.Signal[string]{f.pick, f.email, f.password, f.name, f.username, f.clientID, f.secret, f.step, f.err} {
		sig.Set("")
	}
	f.imap.set(config.Server{}, imapProtocol)
	f.smtp.set(config.Server{}, smtpProtocol)
	f.server.Set(false)
	f.browser.Set(false)
	f.open.Set(true)
}

// stop stops the sign-in or the check the dialog is waiting for.
func (f *accountForm) stop() {
	f.gen++
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
	f.busy.Set(false)
}

// begin starts work the dialog waits for, and gives its generation.
func (f *accountForm) begin(step string, cancel func()) int {
	f.stop()
	f.cancel = cancel
	f.busy.Set(true)
	f.err.Set("")
	f.step.Set(step)
	return f.gen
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
	ui.Watch(f.open.Get, func(open, _ bool) {
		if !open {
			f.stop()
		}
	})
	ui.Dialog(f.open, func(ui.Element) {
		ui.Column().Style(s.Width(440), s.Gap(16)).Children(func() {
			ui.Show(func() bool { return f.pick.Get() == "" }, a.pickProvider, func() {
				ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Margin(0, 0, 0, -8)).Children(func() {
					kit.IconButton("back", iconChevronLeft, locales.AccountBack(), locales.AccountBack()).Disabled(f.busy).OnClick(func() {
						f.err.Set("")
						f.pick.Set("")
					})
					ui.Text(func() string { return providerTitle(f.pick.Get()) }).Style(dialogTitle)
				})
				ui.Show(func() bool { return f.pick.Get() == pickGoogle }, a.googleStep)
				ui.Show(func() bool { return f.pick.Get() == pickMicrosoft }, a.microsoftStep)
				ui.Show(func() bool { return f.pick.Get() == pickOther }, a.otherStep)
			})
		})
	})
}

func providerTitle(pick string) string {
	switch pick {
	case pickGoogle:
		return "Gmail"
	case pickMicrosoft:
		return "Outlook / Microsoft 365"
	}
	return locales.AccountOtherMail()
}

// pickProvider lists the providers, as Apple Mail and Outlook do before
// they ask for anything.
func (a *App) pickProvider() {
	f := &a.form
	ui.Text(locales.AccountAdd()).Style(dialogTitle)
	ui.Column().Style(s.Gap(6)).Children(func() {
		for _, p := range []string{pickGoogle, pickMicrosoft, pickOther} {
			label := providerTitle(p)
			kit.Button("").Key("pick-"+p).Label(label).Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(label).Style(s.Grow(1))
				ui.Icon(iconChevronRight).Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
			}).OnClick(func() { a.openProvider(p) })
		}
	})
	ui.Row().Style(s.Justify(s.End)).Children(func() {
		kit.Button(locales.Cancel()).OnClick(func() { f.open.Set(false) })
	})
}

// openProvider shows a provider's step. Microsoft has a single way in, which
// starts at once when its client is set.
func (a *App) openProvider(pick string) {
	f := &a.form
	f.err.Set("")
	switch pick {
	case pickGoogle:
		f.clientID.Set(a.settings.GoogleClientID)
		f.secret.Set(a.settings.GoogleClientSecret)
	case pickMicrosoft:
		f.clientID.Set(a.settings.MicrosoftClientID)
	}
	f.pick.Set(pick)
	if pick == pickMicrosoft && a.provider(config.KindGraph).Configured() {
		a.signIn(config.KindGraph, "")
	}
}

// formButtons ends a step of the dialog: what it waits for, Cancel, and
// the step's action, which Enter presses.
func (a *App) formButtons(label string, primary bool, ready func() bool, do func()) {
	f := &a.form
	ui.Row().Style(s.Gap(8), s.Justify(s.End), s.Align(s.Center)).Children(func() {
		ui.Show(f.busy, func() {
			ui.Spinner()
			ui.Text(f.step).Style(mutedGrow)
		})
		kit.Button(locales.Cancel()).OnClick(func() { f.open.Set(false) })
		off := func() bool { return f.busy.Get() || !ready() }
		if primary {
			ui.PrimaryButton(label).Key("submit").Disabled(off).OnClick(do)
		} else {
			kit.Button(label).Key("submit").Disabled(off).OnClick(do)
		}
		ui.Shortcut(0, ui.KeyEnter, func() {
			if !ui.Untrack(off) {
				do()
			}
		})
	})
}

func (a *App) addressFields(password string) {
	f := &a.form
	ui.Field(locales.AccountEmail(), func() {
		ui.TextInput(f.email).Keyboard(ui.KeyboardEmail).Placeholder("you@example.com").Key("email").AutoFocus().Disabled(f.busy)
	})
	ui.Field(password, func() {
		ui.TextInput(f.password).Password(true).Key("password").Disabled(f.busy)
	})
}

func (a *App) nameField() {
	f := &a.form
	ui.Field(locales.AccountYourName(), func() {
		ui.TextInput(f.name).Placeholder(locales.AccountYourNameHint()).Key("name").Disabled(f.busy)
	})
}

func (a *App) passwordReady() bool {
	f := &a.form
	return strings.Contains(f.email.Get(), "@") && f.password.Get() != ""
}

// googleStep signs in to Gmail in the browser when the user has a Google
// client, and with an app password over IMAP otherwise.
func (a *App) googleStep() {
	f := &a.form
	browser := a.provider(config.KindGmail).Configured()
	if browser {
		ui.PrimaryButton(locales.AccountSignInGoogle()).Key("signin-gmail").Disabled(f.busy).
			OnClick(func() { a.signIn(config.KindGmail, "") })
		kit.Muted(locales.AccountOrAppPassword())
	}
	ui.Column().Style(s.Gap(12)).Children(func() {
		a.addressFields(locales.AccountAppPassword())
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Margin(-8, 0, 0)).Children(func() {
			kit.Muted(locales.AccountAppPasswordNote())
			kit.Link(locales.AccountAppPasswordCreate(), "https://myaccount.google.com/apppasswords")
		})
		a.nameField()
		if !browser {
			ui.Collapsible(locales.AccountGoogleBrowser(), f.browser, func() {
				ui.Column().Style(s.Gap(12), s.Padding(8, 0, 0)).Children(func() {
					kit.Muted(locales.AccountGoogleClientSteps())
					kit.Link(locales.AccountOpenGoogleCloud(), "https://console.cloud.google.com/auth/clients")
					ui.Field(locales.ClientsGoogleID(), func() {
						ui.TextInput(f.clientID).Keyboard(ui.KeyboardASCII).Key("client-id").Disabled(f.busy)
					})
					ui.Field(locales.ClientsGoogleSecret(), func() {
						ui.TextInput(f.secret).Password(true).Key("client-secret").Disabled(f.busy)
					})
					ui.Row().Children(func() {
						kit.Button(locales.AccountSignInGoogle()).Key("signin-gmail").
							Disabled(func() bool { return f.busy.Get() || strings.TrimSpace(f.clientID.Get()) == "" }).
							OnClick(func() {
								a.keepClient(config.KindGmail)
								a.signIn(config.KindGmail, "")
							})
					})
				})
			})
		}
	})
	formError(f.err)
	a.formButtons(locales.AccountAddButton(), !browser, a.passwordReady, a.addAccount)
}

// microsoftStep signs in in the browser, which needs the client of an app
// the user registered with Microsoft.
func (a *App) microsoftStep() {
	f := &a.form
	if !a.provider(config.KindGraph).Configured() {
		ui.Column().Style(s.Gap(12)).Children(func() {
			kit.Muted(locales.AccountMicrosoftClientSteps())
			kit.Link(locales.AccountOpenEntra(), "https://entra.microsoft.com/#view/Microsoft_AAD_RegisteredApps/ApplicationsListBlade")
			ui.Field(locales.ClientsMicrosoftID(), func() {
				ui.TextInput(f.clientID).Keyboard(ui.KeyboardASCII).Key("client-id").AutoFocus().Disabled(f.busy)
			})
		})
	}
	formError(f.err)
	a.formButtons(locales.AccountSignInMicrosoft(), true,
		func() bool { return strings.TrimSpace(f.clientID.Get()) != "" },
		func() {
			a.keepClient(config.KindGraph)
			a.signIn(config.KindGraph, "")
		})
}

// otherStep adds an IMAP account, finding its servers unless the user
// gives them.
func (a *App) otherStep() {
	f := &a.form
	ui.Column().Style(s.Gap(12)).Children(func() {
		a.addressFields(locales.AccountPassword())
		a.nameField()
		ui.Collapsible(locales.AccountServerSettings(), f.server, func() {
			ui.Column().Style(s.Gap(12), s.Padding(8, 0, 0)).Children(func() {
				serverInputs(imapProtocol, f.imap, locales.AccountAutomatic(), f.busy)
				serverInputs(smtpProtocol, f.smtp, locales.AccountAutomatic(), f.busy)
				ui.Field(locales.AccountUsername(), func() {
					ui.TextInput(f.username).Keyboard(ui.KeyboardASCII).Placeholder(locales.AccountUsernameHint()).Key("username").Disabled(f.busy)
				})
			})
		})
	})
	formError(f.err)
	a.formButtons(locales.AccountAddButton(), true, a.passwordReady, a.addAccount)
}

// keepClient keeps the client typed in the dialog in Settings, where
// sign-ins look for it.
func (a *App) keepClient(kind string) {
	f := &a.form
	id := strings.TrimSpace(f.clientID.Peek())
	if kind == config.KindGmail {
		secret := strings.TrimSpace(f.secret.Peek())
		if a.settings.GoogleClientID == id && a.settings.GoogleClientSecret == secret {
			return
		}
		a.settings.GoogleClientID, a.settings.GoogleClientSecret = id, secret
	} else {
		if a.settings.MicrosoftClientID == id {
			return
		}
		a.settings.MicrosoftClientID = id
	}
	a.saveSettings()
}

// addAccount finds the IMAP server when the form leaves it blank, signs in
// to check what the form says, and keeps the account. A blank SMTP server
// is looked for after.
func (a *App) addAccount() {
	f := &a.form
	var server, smtp config.Server
	var err error
	if f.pick.Peek() == pickGoogle {
		server, smtp = gmailIMAP, gmailSMTP
	} else {
		server, err = f.imap.server(imapProtocol)
		if err == nil && !f.smtp.blank() {
			smtp, err = f.smtp.server(smtpProtocol)
		}
	}
	if err != nil {
		f.err.Set(err.Error())
		return
	}
	step := locales.AccountSigningIn()
	if server.Host == "" {
		step = locales.AccountFindingServer()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	gen := f.begin(step, cancel)
	email, password, name, username := strings.TrimSpace(f.email.Peek()), f.password.Peek(), f.name.Peek(), strings.TrimSpace(f.username.Peek())
	go func() {
		defer cancel()
		if server.Host == "" {
			found, err := discover.IMAP(ctx, email, a.http)
			if err != nil {
				a.post(func() {
					if f.gen != gen {
						return
					}
					f.stop()
					f.server.Set(true)
					f.err.Set(locales.AccountNoImapServer())
				})
				return
			}
			server = found
			a.post(func() {
				if f.gen != gen {
					return
				}
				f.imap.set(server, imapProtocol)
				f.step.Set(locales.AccountSigningIn())
			})
		}
		if username == "" {
			username = email
		}
		err := testServers(ctx, server, smtp, username, password)
		a.post(func() {
			if f.gen != gen {
				return
			}
			f.stop()
			if err != nil {
				if f.pick.Peek() == pickOther {
					f.server.Set(true)
				}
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
	// gen changes as the dialog opens, so that a check of the servers
	// finishing after it was opened again keeps nothing.
	gen int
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
	f.gen++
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
					ui.TextInput(f.caldav).Keyboard(ui.KeyboardURL).Placeholder(locales.AccountAutomatic()).Key("caldav").Disabled(f.busy)
				})
				ui.Field(locales.AccountUsername(), func() {
					ui.TextInput(f.username).Keyboard(ui.KeyboardASCII).Placeholder(locales.AccountUsernameHint()).Key("username").Disabled(f.busy)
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
	password, gen := f.password.Peek(), f.gen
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
			if f.gen != gen || !f.open.Peek() {
				return
			}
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
					// The servers go back to the ones the kept password is for.
					a.accounts.List[i] = old
					if err := a.saveAccounts(); err != nil {
						log.Printf("accounts: %v", err)
					}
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
