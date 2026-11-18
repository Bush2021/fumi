package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/emersion/go-message/mail"

	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
)

// unsubscription is the question an unsubscribe asks first.
type unsubscription struct {
	open bool
	m    store.Message
	u    mailmime.Unsubscribe
	busy bool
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
	return slices.Contains(a.settings.Unsubscribed, strings.ToLower(addr))
}

// unsubscribeButton offers to leave the list a message came from, beside
// its sender.
func (a *App) unsubscribeButton(c *ui.Context, m store.Message) {
	u, ok := a.unsubscribeOf(m)
	if !ok {
		return
	}
	if a.unsubscribed(m.From.Addr) {
		kit.Muted(c, "已退订").Shrink(0)
		return
	}
	btn := ui.ButtonBase(c.Key("unsubscribe")).Label("退订").Padding(0, 6).Radius(4).Cursor(ui.CursorPointer).Shrink(0)
	btn.Children(func() { ui.Text(c, "退订").FontSize(12).TextColor(c.Theme().TextMuted).Underline() })
	if btn.Clicked() {
		a.unsub = unsubscription{open: true, m: m, u: u}
	}
}

func (a *App) unsubscribeDialog(c *ui.Context) {
	f := &a.unsub
	if !f.open {
		return
	}
	who := f.m.From.Label()
	how := "Fumi 会替你发一封退订邮件。"
	switch {
	case f.u.OneClick:
		how = "Fumi 会替你通知发件人，以后不再收到这类邮件。"
	case f.u.Mail == "":
		how = "退订页面会在浏览器里打开。"
	}
	switch ui.AlertDialog(c, &f.open, "退订 "+who+"？", how, "取消", "确认退订") {
	case 1:
		a.unsubscribe(f.m, f.u)
		*f = unsubscription{}
	case 0, ui.AlertDismissed:
		*f = unsubscription{}
	}
}

// unsubscribe leaves the list of a message: by a POST where it takes one
// (RFC 8058), else by mail, else on its web page.
func (a *App) unsubscribe(m store.Message, u mailmime.Unsubscribe) {
	done := func(err error) {
		if err != nil {
			log.Printf("unsubscribe %s: %v", m.From.Addr, err)
			a.notice = "没能退订：" + errorText(err)
			return
		}
		a.settings.Unsubscribed = append(a.settings.Unsubscribed, strings.ToLower(m.From.Addr))
		a.saveSettings()
		a.toasts = append(a.toasts, ui.Toast{Title: "已退订 " + m.From.Label(), Type: "success"})
	}
	switch {
	case u.OneClick:
		client := *a.http
		// RFC 8058: the POST alone does it; a redirect is the sender's
		// business, not a page to follow.
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		go func() {
			err := postUnsubscribe(&client, u.Web)
			a.update(func() { done(err) })
		}()
	case u.Mail != "":
		addr, subject, body, ok := mailmime.MailTo(u.Mail)
		acc, found := a.account(m.Account)
		if !ok || !found {
			done(errors.New("退订地址看不懂"))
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
		return fmt.Errorf("发件人的服务器回答 %s", resp.Status)
	}
	return nil
}

func cmpOr(s, or string) string {
	if strings.TrimSpace(s) == "" {
		return or
	}
	return s
}
