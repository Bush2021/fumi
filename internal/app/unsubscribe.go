package app

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/emersion/go-message/mail"

	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// unsubscription is the question an unsubscribe asks first.
type unsubscription struct {
	open *ui.Signal[bool]
	m    store.Message
	u    mailmime.Unsubscribe
}

func (q *unsubscription) init() {
	if q.open == nil {
		q.open = ui.NewSignal(false)
	}
}

// unsubscribeOf is how a message lets its reader leave its list, none
// when it does not, or when the account sent it.
func (a *App) unsubscribeOf(m store.Message) (mailmime.Unsubscribe, bool) {
	if m.ListUnsubscribe == "" {
		return mailmime.Unsubscribe{}, false
	}
	if acc, ok := a.account(m.Account); ok {
		for _, id := range acc.Identities() {
			if strings.EqualFold(id.Email, m.From.Addr) {
				return mailmime.Unsubscribe{}, false
			}
		}
	}
	u := mailmime.ParseUnsubscribe(m.ListUnsubscribe, m.OneClick)
	return u, u.Web != "" || u.Mail != ""
}

// unsubscribed tells a sender the user left the list of.
func (a *App) unsubscribed(addr string) bool {
	return slices.Contains(a.shownSettings.Get().Unsubscribed, strings.ToLower(addr))
}

// unsubscribeButton offers to leave the list a message came from, beside
// its sender.
func (a *App) unsubscribeButton(m store.Message) {
	u, ok := a.unsubscribeOf(m)
	if !ok {
		return
	}
	ui.Show(func() bool { return a.unsubscribed(m.From.Addr) }, func() {
		kit.Muted(locales.UnsubscribeDone()).Style(s.NoShrink(true))
	}, func() {
		ui.ButtonBase().Key("unsubscribe").Label(locales.UnsubscribeButton()).Style(unsubscribeLook).Children(func() {
			ui.Text(locales.UnsubscribeButton()).Style(unsubscribeText)
		}).OnClick(func() {
			q := &a.unsub
			q.init()
			q.m, q.u = m, u
			q.open.Set(true)
		})
	})
}

var (
	unsubscribeLook = s.Of(s.Padding(0, 6), s.Radius(4), s.Cursor(s.CursorPointer), s.NoShrink(true))
	unsubscribeText = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Underline(true))
)

func (a *App) unsubscribeDialog() {
	q := &a.unsub
	q.init()
	how := func() string {
		switch {
		case q.u.OneClick:
			return locales.UnsubscribeOneClick()
		case q.u.Mail == "":
			return locales.UnsubscribeByWeb()
		}
		return locales.UnsubscribeByMail()
	}
	ui.AlertDialog(q.open, func() string { return locales.UnsubscribeTitle(q.m.From.Label()) }, how,
		ui.AlertButton{Label: locales.Cancel()},
		ui.AlertButton{Label: locales.UnsubscribeConfirm(), OnClick: func() { a.unsubscribe(q.m, q.u) }})
}

// unsubscribe leaves the list of a message: by a POST where it takes one
// (RFC 8058), else by mail, else on its web page.
func (a *App) unsubscribe(m store.Message, u mailmime.Unsubscribe) {
	done := func(err error) {
		if err != nil {
			log.Printf("unsubscribe %s: %v", m.From.Addr, err)
			a.fail(func() string { return locales.UnsubscribeFailed(errorText(err)) })
			return
		}
		a.settings.Unsubscribed = append(a.settings.Unsubscribed, strings.ToLower(m.From.Addr))
		a.saveSettings()
		a.toast(func() ui.Toast { return ui.Toast{Title: locales.UnsubscribeDoneFrom(m.From.Label()), Type: "success"} })
	}
	switch {
	case u.OneClick:
		client := *a.http
		// RFC 8058: the POST alone does it; a redirect is the sender's
		// business, not a page to follow.
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		go func() {
			err := postUnsubscribe(&client, u.Web)
			a.post(func() { done(err) })
		}()
	case u.Mail != "":
		addr, subject, body, ok := mailmime.MailTo(u.Mail)
		acc, found := a.account(m.Account)
		if !ok || !found {
			done(errors.New(locales.UnsubscribeBadAddress()))
			return
		}
		id := acc.Identity("")
		for _, r := range slices.Concat(m.Recipients.To, m.Recipients.Cc) {
			if alias := acc.Identity(r.Addr); strings.EqualFold(alias.Email, r.Addr) {
				id = alias
				break
			}
		}
		msg := mailout.Message{From: &mail.Address{Name: id.Name, Address: id.Email}, To: []*mail.Address{{Address: addr}},
			Subject: cmpOr(subject, "unsubscribe"), Text: cmpOr(body, "unsubscribe"), Date: time.Now()}
		a.queue(mailout.Item{Account: acc.ID, From: id.Email, Rcpt: msg.Recipients(), Subject: msg.Subject}, msg,
			func(_ mailout.Item, err error) { done(err) })
	default:
		done(mygo.Shell.OpenExternal(u.Web))
	}
}

func postUnsubscribe(client *http.Client, url string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader("List-Unsubscribe=One-Click"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return errors.New(locales.UnsubscribeServerSaid(resp.Status))
	}
	return nil
}

func cmpOr(s, or string) string {
	if strings.TrimSpace(s) == "" {
		return or
	}
	return s
}
