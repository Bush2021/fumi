package app

import (
	"cmp"
	"fmt"
	"html"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/emersion/go-message/mail"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/invite"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
)

// answers say an answer to an invitation: as a button, in the subject of
// the reply, and in its text.
var answers = []struct {
	status, button, subject, done string
}{
	{invite.Accepted, "接受", "已接受：", "已接受"},
	{invite.Tentative, "暂定", "暂定：", "暂定参加"},
	{invite.Declined, "拒绝", "已拒绝：", "已拒绝"},
}

func answerOf(status string) (string, string, string) {
	for _, a := range answers {
		if a.status == status {
			return a.button, a.subject, a.done
		}
	}
	return "", "", ""
}

// invitation returns the event a message carries, parsed once.
func (a *App) invitation(m store.Message, b store.Body) *invite.Invite {
	r := &a.reader
	if inv, ok := r.invites[m.ID]; ok {
		return inv
	}
	inv, err := invite.Parse(b.Calendar)
	if err != nil {
		log.Printf("invite %d: %v", m.ID, err)
	}
	r.invites[m.ID] = inv
	return inv
}

// inviteCard shows the event a message carries above its text, with the
// user's answer to it.
func (a *App) inviteCard(c *ui.Context, m store.Message) {
	b, ok := a.reader.bodies[m.ID]
	if !ok || b.Calendar == "" {
		return
	}
	inv := a.invitation(m, b)
	if inv == nil {
		return
	}
	t := c.Theme()
	acc, _ := a.account(m.Account)
	ui.Column(c.Key("invite")).FillWidth().Gap(6).Padding(12, 16).Radius(kit.PanelRadius).Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconCalendar).Size(18, 18).TextColor(t.Accent)
			summary := inv.Summary
			if summary == "" {
				summary = "（无标题的日程）"
			}
			title := ui.Text(c, summary).FontWeight(600).Grow(1).MinWidth(0).Selectable()
			if inv.Cancelled {
				title.TextColor(t.TextMuted).Strikethrough()
				ui.Badge(c, "已取消")
			}
		})
		when := eventTime(inv, time.Now())
		if inv.Recurs {
			when += " · 重复"
		}
		ui.Text(c, when).Selectable()
		if inv.Location != "" {
			kit.Muted(c, inv.Location).Selectable()
		}
		people := ""
		if inv.Organizer.Addr != "" {
			people = "组织者 " + personName(inv.Organizer)
		}
		if n := len(inv.Attendees); n > 0 && inv.Method != invite.Reply {
			if people != "" {
				people += " · "
			}
			people += fmt.Sprintf("%d 位参加者", n)
		}
		if people != "" {
			kit.Muted(c, people)
		}
		if inv.Method == invite.Reply && len(inv.Attendees) > 0 {
			who := inv.Attendees[0]
			if _, _, done := answerOf(who.Status); done != "" {
				ui.Text(c, personName(who)+" "+done).FontWeight(600)
			}
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Margin(6, 0, 0, 0).Children(func() {
			if a.canAnswer(inv, acc) {
				answered := a.answered(inv, acc)
				for _, ans := range answers {
					var btn ui.Element
					if answered == ans.status {
						btn = ui.PrimaryButton(c.Key("answer-"+ans.status), ans.button)
					} else {
						btn = kit.Button(c.Key("answer-"+ans.status), ans.button)
					}
					if btn.Clicked() && answered != ans.status {
						a.answer(m, inv, acc, ans.status)
					}
				}
				if _, _, done := answerOf(answered); done != "" {
					// The answer shows at once; until the reply leaves, the
					// card says it has not.
					waiting := slices.ContainsFunc(a.outgoing, func(it mailout.Item) bool { return it.Answers == m.ID && !it.Sent })
					if waiting {
						kit.Muted(c, "你"+done+"，回复还在发件箱里")
					} else {
						kit.Muted(c, "你"+done)
					}
				}
			}
			ui.Spacer(c)
			if kit.Button(c.Key("export"), "导出 .ics…").Clicked() {
				a.exportEvent(inv, b.Calendar)
			}
		})
	})
}

// canAnswer tells an invitation the account can answer: one asking, not
// called off, from someone else.
func (a *App) canAnswer(inv *invite.Invite, acc config.Account) bool {
	return inv.Method == invite.Request && !inv.Cancelled && inv.Organizer.Addr != "" &&
		!slices.ContainsFunc(acc.Identities(), func(id config.Identity) bool { return strings.EqualFold(inv.Organizer.Addr, id.Email) })
}

// invitee is the account's address an invitation lists as an attendee,
// its own when it lists none of them.
func invitee(inv *invite.Invite, acc config.Account) (config.Identity, invite.Person, bool) {
	for _, id := range acc.Identities() {
		if att, ok := inv.Attendee(id.Email); ok {
			return id, att, true
		}
	}
	return acc.Identity(""), invite.Person{}, false
}

// answered is the account's answer to the invitation as it is now, ""
// when it has none.
func (a *App) answered(inv *invite.Invite, acc config.Account) string {
	if ans, ok := a.settings.Answers[answerKey(acc, inv)]; ok && ans.Sequence >= inv.Sequence {
		return ans.Status
	}
	if _, me, ok := invitee(inv, acc); ok && me.Status != invite.NeedsAction {
		return me.Status
	}
	return ""
}

// answer sends the organizer the account's answer to an invitation.
func (a *App) answer(m store.Message, inv *invite.Invite, acc config.Account, status string) {
	_, subject, done := answerOf(status)
	id, att, _ := invitee(inv, acc)
	me := invite.Person{Name: cmp.Or(id.Name, att.Name), Addr: id.Email}
	name := cmp.Or(me.Name, id.Email)
	reply, err := inv.Reply(me, status, time.Now())
	if err != nil {
		a.notice = "回复没能生成：" + err.Error()
		return
	}
	refs := append(store.MessageIDs(m.References), m.MessageID)
	msg := mailout.Message{
		From:     &mail.Address{Name: id.Name, Address: id.Email},
		To:       []*mail.Address{{Name: inv.Organizer.Name, Address: inv.Organizer.Addr}},
		Subject:  subject + inv.Summary,
		Text:     name + " " + done + "：" + inv.Summary,
		Calendar: reply, CalendarMethod: invite.Reply,
		InReplyTo: m.MessageID, References: refs,
	}
	msg.HTML = "<p>" + html.EscapeString(msg.Text) + "</p>"
	if m.MessageID == "" {
		msg.InReplyTo, msg.References = "", nil
	}
	if a.settings.Answers == nil {
		a.settings.Answers = map[string]config.Answer{}
	}
	a.settings.Answers[answerKey(acc, inv)] = config.Answer{Status: status, Sequence: inv.Sequence}
	a.saveSettings()
	a.queue(mailout.Item{Account: acc.ID, From: id.Email, Rcpt: msg.Recipients(), Subject: msg.Subject, Answers: m.ID}, msg, func(_ mailout.Item, err error) {
		if err != nil {
			a.notice = "邮件没能放进发件箱：" + err.Error()
		}
	})
}

// answerKey is where Settings.Answers keeps an account's answer: the same
// invitation can come to several accounts, each answering for itself.
func answerKey(acc config.Account, inv *invite.Invite) string {
	return acc.ID + "/" + inv.UID
}

// exportEvent saves the invitation as an .ics file, for a calendar app.
func (a *App) exportEvent(inv *invite.Invite, data string) {
	name := safeName(inv.Summary)
	if inv.Summary == "" {
		name = "event"
	}
	parent := a.win
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: parent, Title: "导出日程", DefaultPath: name + ".ics",
			Filters: []mygo.FileFilter{{Name: "iCalendar", Extensions: []string{"ics"}}}})
		if err != nil || path == "" {
			return
		}
		err = os.WriteFile(path, []byte(data), 0o600)
		a.update(func() {
			if err != nil {
				a.notice = "日程没能导出：" + err.Error()
				return
			}
			a.toasts = append(a.toasts, ui.Toast{ID: "export", Title: "日程已导出", Type: "success"})
		})
	}()
}

func personName(p invite.Person) string {
	if p.Name != "" {
		return p.Name
	}
	return p.Addr
}

var weekdays = [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// eventTime says when an event is, in the local time.
func eventTime(inv *invite.Invite, now time.Time) string {
	day := func(t time.Time) string {
		s := fmt.Sprintf("%d月%d日 %s", t.Month(), t.Day(), weekdays[t.Weekday()])
		if t.Year() != now.Year() {
			s = fmt.Sprintf("%d年", t.Year()) + s
		}
		return s
	}
	if inv.AllDay {
		last := inv.End.AddDate(0, 0, -1)
		if !last.After(inv.Start) {
			return day(inv.Start) + " · 全天"
		}
		return day(inv.Start) + " – " + day(last) + " · 全天"
	}
	s := inv.Start.Local()
	if !inv.End.After(inv.Start) {
		return day(s) + " " + s.Format("15:04")
	}
	e := inv.End.Local()
	if day(s) == day(e) {
		return day(s) + " " + s.Format("15:04") + " – " + e.Format("15:04")
	}
	return day(s) + " " + s.Format("15:04") + " – " + day(e) + " " + e.Format("15:04")
}
