package app

import (
	"cmp"
	"html"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/emersion/go-message/mail"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/invite"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// answerText says an answer to an invitation: as a button, in the subject
// and text of the reply, as an attendee's on a reply, and as the user's
// own, sent or still in the outbox.
type answerText struct {
	status  string
	button  func() string
	subject func(summary string) string
	text    func(name, summary string) string
	theirs  func(name string) string
	yours   func() string
	waiting func() string
}

var answers = []answerText{
	{invite.Accepted, locales.InvitesAccept, locales.InvitesAcceptedSubject, locales.InvitesAcceptedText,
		locales.InvitesTheyAccepted, locales.InvitesYouAccepted, locales.InvitesYouAcceptedWaiting},
	{invite.Tentative, locales.InvitesTentative, locales.InvitesTentativeSubject, locales.InvitesTentativeText,
		locales.InvitesTheyTentative, locales.InvitesYouTentative, locales.InvitesYouTentativeWaiting},
	{invite.Declined, locales.InvitesDecline, locales.InvitesDeclinedSubject, locales.InvitesDeclinedText,
		locales.InvitesTheyDeclined, locales.InvitesYouDeclined, locales.InvitesYouDeclinedWaiting},
}

func answerOf(status string) (answerText, bool) {
	for _, a := range answers {
		if a.status == status {
			return a, true
		}
	}
	return answerText{}, false
}

// invitation returns the event a message carries, parsed once.
func (a *App) invitation(m store.Message, b store.Body) *invite.Invite {
	r := a.rd()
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
func (a *App) inviteCard(m store.Message) {
	r := a.rd()
	ui.DynamicOn(func() string { return r.bodies.Get()[m.ID].Calendar }, func(calendar string) {
		if calendar == "" {
			return
		}
		if inv := a.invitation(m, store.Body{Calendar: calendar}); inv != nil {
			a.inviteView(m, inv, calendar)
		}
	})
}

var inviteLook = s.Of(s.Width(s.Fill), s.Gap(6), s.Padding(12, 16), s.Radius(kit.PanelRadius), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border))

func (a *App) inviteView(m store.Message, inv *invite.Invite, calendar string) {
	acc, _ := a.account(m.Account)
	ui.Column().Key("invite").Style(inviteLook).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Icon(iconCalendar).Style(s.Width(18), s.Height(18), s.TextColor(s.Palette.Accent))
			summary := inv.Summary
			if summary == "" {
				summary = locales.InvitesNoTitle()
			}
			title := ui.Text(summary).Style(s.FontWeight(600), s.Grow(1), s.MinWidth(0)).Selectable()
			if inv.Cancelled {
				title.Style(s.TextColor(s.Palette.TextMuted), s.Strikethrough(true))
				ui.Badge(locales.InvitesCancelled())
			}
		})
		when := eventTime(inv, time.Now())
		if inv.Recurs {
			when = locales.InvitesRepeats(when)
		}
		ui.Text(when).Selectable()
		if inv.Location != "" {
			kit.Muted(inv.Location).Selectable()
		}
		people := ""
		n := len(inv.Attendees)
		if inv.Method == invite.Reply {
			n = 0
		}
		switch {
		case inv.Organizer.Addr != "" && n > 0:
			people = locales.InvitesOrganizerAndGuests(personName(inv.Organizer), n)
		case inv.Organizer.Addr != "":
			people = locales.InvitesOrganizer(personName(inv.Organizer))
		case n > 0:
			people = locales.InvitesGuests(n)
		}
		if people != "" {
			kit.Muted(people)
		}
		if inv.Method == invite.Reply && len(inv.Attendees) > 0 {
			who := inv.Attendees[0]
			if ans, ok := answerOf(who.Status); ok {
				ui.Text(ans.theirs(personName(who))).Style(s.FontWeight(600))
			}
		}
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Margin(6, 0, 0, 0)).Children(func() {
			if a.canAnswer(inv, acc) {
				ui.DynamicOn(func() string {
					a.shownSettings.Get()
					return a.answered(inv, acc)
				}, func(answered string) {
					for _, ans := range answers {
						if answered == ans.status {
							ui.PrimaryButton(ans.button()).Key("answer-" + ans.status)
						} else {
							kit.Button(ans.button()).Key("answer-" + ans.status).OnClick(func() { a.answer(m, inv, acc, ans.status) })
						}
					}
					if ans, ok := answerOf(answered); ok {
						// The answer shows at once; until the reply leaves, the
						// card says it has not.
						kit.Muted(func() string {
							if slices.ContainsFunc(a.outgoing.Get(), func(it mailout.Item) bool { return it.Answers == m.ID && !it.Sent }) {
								return ans.waiting()
							}
							return ans.yours()
						})
					}
				})
			}
			ui.Spacer()
			kit.Button(locales.InvitesExport()).Key("export").OnClick(func() { a.exportEvent(inv, calendar) })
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
	ans, _ := answerOf(status)
	id, att, _ := invitee(inv, acc)
	me := invite.Person{Name: cmp.Or(id.Name, att.Name), Addr: id.Email}
	name := cmp.Or(me.Name, id.Email)
	reply, err := inv.Reply(me, status, time.Now())
	if err != nil {
		a.fail(func() string { return locales.InvitesReplyFailed(err.Error()) })
		return
	}
	refs := append(store.MessageIDs(m.References), m.MessageID)
	msg := mailout.Message{
		From:     &mail.Address{Name: id.Name, Address: id.Email},
		To:       []*mail.Address{{Name: inv.Organizer.Name, Address: inv.Organizer.Addr}},
		Subject:  ans.subject(inv.Summary),
		Text:     ans.text(name, inv.Summary),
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
	key := answerKey(acc, inv)
	prev, had := a.settings.Answers[key]
	a.settings.Answers[key] = config.Answer{Status: status, Sequence: inv.Sequence}
	a.saveSettings()
	a.queue(mailout.Item{Account: acc.ID, From: id.Email, Rcpt: msg.Recipients(), Subject: msg.Subject, Answers: m.ID}, msg, 0, func(_ mailout.Item, err error) {
		if err != nil {
			// The answer did not go: it can be given again.
			if had {
				a.settings.Answers[key] = prev
			} else {
				delete(a.settings.Answers, key)
			}
			a.saveSettings()
			a.fail(func() string { return locales.InvitesQueueFailed(err.Error()) })
		}
	})
}

// answerKey is where Settings.Answers keeps an account's answer: the same
// invitation can come to several accounts, each answering for itself, and
// each occurrence of a recurring event is answered apart.
func answerKey(acc config.Account, inv *invite.Invite) string {
	if inv.RecurrenceID != "" {
		return acc.ID + "/" + inv.UID + "/" + inv.RecurrenceID
	}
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
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: parent, Title: locales.InvitesExportTitle(), DefaultPath: name + ".ics",
			Filters: []mygo.FileFilter{{Name: "iCalendar", Extensions: []string{"ics"}}}})
		if err != nil || path == "" {
			return
		}
		err = os.WriteFile(path, []byte(data), 0o600)
		a.post(func() {
			if err != nil {
				a.fail(func() string { return locales.InvitesExportFailed(err.Error()) })
				return
			}
			a.toast(func() ui.Toast { return ui.Toast{ID: "export", Title: locales.InvitesExported(), Type: "success"} })
		})
	}()
}

func personName(p invite.Person) string {
	if p.Name != "" {
		return p.Name
	}
	return p.Addr
}

// eventTime says when an event is, in the local time.
func eventTime(inv *invite.Invite, now time.Time) string {
	day := func(t time.Time, skeleton string) string {
		if t.Year() != now.Year() {
			skeleton = "y" + skeleton
		}
		return formatDate(t, skeleton)
	}
	if inv.AllDay {
		last := inv.End.AddDate(0, 0, -1)
		if !last.After(inv.Start) {
			return locales.InvitesAllDay(day(inv.Start, "MMMEd"))
		}
		return locales.InvitesAllDaySpan(day(inv.Start, "MMMEd"), day(last, "MMMEd"))
	}
	s := inv.Start.Local()
	if !inv.End.After(inv.Start) {
		return day(s, "MMMEdjm")
	}
	e := inv.End.Local()
	if midnight(s).Equal(midnight(e)) {
		return day(s, "MMMEdjm") + " – " + formatDate(e, "jm")
	}
	return day(s, "MMMEdjm") + " – " + day(e, "MMMEdjm")
}
