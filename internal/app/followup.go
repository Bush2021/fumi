package app

import (
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/locales"
)

// remindDays are the waits for a reply the composer offers, in days.
var remindDays = []int{1, 3, 7}

func remindText(days int) string {
	if days == 0 {
		return locales.ComposeRemindOff()
	}
	return locales.ComposeRemindAfter(days)
}

// remindButton chooses whether to be told if no one replies to the
// message; it is in the accent while on.
func remindButton(cm *composer) {
	on := func() bool { return cm.remind.Get() != 0 }
	kit.IconButton("remind", iconBell, locales.ComposeRemind(), "").
		Tooltip(func() string {
			if d := cm.remind.Get(); d != 0 {
				return locales.ComposeRemindTip(remindText(d))
			}
			return locales.ComposeRemind()
		}).
		Style(s.When(on, s.TextColor(s.Palette.Accent))).
		Menu(func(m *ui.Menu) {
			cur := cm.remind.Peek()
			for _, d := range append([]int{0}, remindDays...) {
				m.Item(remindText(d)).Radio(cur == d).OnClick(func() { cm.remind.Set(d) })
			}
		})
}

// remindLater keeps a reminder of a message just sent, at sent, if its
// composer asked for one.
func (a *App) remindLater(cm *composer, account, subject string, sent time.Time) {
	days := cm.remind.Peek()
	if days == 0 || cm.messageID == "" {
		return
	}
	a.dropReminder(cm.messageID)
	a.settings.Reminders = append(a.settings.Reminders, config.Reminder{Account: account, MessageID: cm.messageID, Subject: subject,
		Sent: sent, Due: sent.AddDate(0, 0, days)})
	a.saveSettings()
	a.scheduleWake()
}

// dropReminder forgets the reminder of a message, as one taken back.
func (a *App) dropReminder(messageID string) {
	n := len(a.settings.Reminders)
	a.settings.Reminders = slices.DeleteFunc(slices.Clone(a.settings.Reminders), func(r config.Reminder) bool { return r.MessageID == messageID })
	if len(a.settings.Reminders) != n {
		a.saveSettings()
		a.unanswered.Set(slices.DeleteFunc(slices.Clone(a.unanswered.Peek()), func(u unanswered) bool { return u.MessageID == messageID }))
	}
}

// unanswered is a reminder come due with no reply, which the inbox shows.
type unanswered struct {
	config.Reminder
	thread, mailbox int64
}

// ownAddresses are the user's addresses, lowercase.
func (a *App) ownAddresses() map[string]bool {
	out := map[string]bool{}
	for _, acc := range a.accounts.List {
		for _, id := range acc.Identities() {
			out[strings.ToLower(id.Email)] = true
		}
	}
	return out
}

// checkReminders finds the reminders whose messages someone answered, and
// those come due with no reply. It runs off the main thread.
func (a *App) checkReminders(rs []config.Reminder, mine map[string]bool) (due []unanswered, answered []string) {
	now := time.Now()
	for _, r := range rs {
		thread, mailbox, from, err := a.store.Replies(r.Account, r.MessageID)
		if err != nil {
			log.Printf("reminders: %v", err)
			continue
		}
		if slices.ContainsFunc(from, func(f string) bool { return !mine[strings.ToLower(f)] }) {
			answered = append(answered, r.MessageID)
			continue
		}
		if !r.Due.After(now) {
			due = append(due, unanswered{r, thread, mailbox})
		}
	}
	return due, answered
}

// showReminders forgets the reminders answered, shows those due, and
// tells of each that came due since the last time.
func (a *App) showReminders(due []unanswered, answered []string) {
	rs := slices.DeleteFunc(slices.Clone(a.settings.Reminders), func(r config.Reminder) bool { return slices.Contains(answered, r.MessageID) })
	changed := len(rs) != len(a.settings.Reminders)
	// Those dismissed while the check ran stay gone.
	due = slices.DeleteFunc(due, func(u unanswered) bool {
		return !slices.ContainsFunc(rs, func(r config.Reminder) bool { return r.MessageID == u.MessageID })
	})
	for i := range rs {
		if rs[i].Told || !slices.ContainsFunc(due, func(u unanswered) bool { return u.MessageID == rs[i].MessageID }) {
			continue
		}
		rs[i].Told, changed = true, true
		if a.settings.Quiet {
			continue
		}
		u := due[slices.IndexFunc(due, func(u unanswered) bool { return u.MessageID == rs[i].MessageID })]
		o := mygo.NotificationOptions{Title: locales.FollowupNoReply(daysSince(u.Sent, time.Now())), Body: subject(u.Subject)}
		if u.thread != 0 {
			o.ID = "thread/" + strconv.FormatInt(u.mailbox, 10) + "/" + strconv.FormatInt(u.thread, 10)
		}
		a.showNotification(o)
	}
	if changed {
		a.settings.Reminders = rs
		a.saveSettings()
	}
	a.unanswered.Set(due)
}

func daysSince(t, now time.Time) int { return max(int(now.Sub(t).Hours()/24), 1) }

// unansweredList shows above the inbox the messages sent that no one
// answered in the time the user gave them.
func (a *App) unansweredList() {
	l := &a.list
	shown := ui.NewMemoFunc(func() []unanswered {
		src := l.src.Get()
		return slices.DeleteFunc(slices.Clone(a.unanswered.Get()), func(u unanswered) bool { return !src.unified && u.Account != src.account })
	}, func(x, y []unanswered) bool {
		return slices.EqualFunc(x, y, func(p, q unanswered) bool { return p == q })
	})
	ui.Show(func() bool {
		src := l.src.Get()
		return src.inbox && src.query == "" && len(shown.Get()) > 0
	}, func() {
		ui.Column().Key("unanswered").Style(s.Padding(0, 8, 8, 8), s.Gap(4)).Children(func() {
			ui.For(shown, func(u unanswered) string { return u.MessageID }, func(u unanswered) {
				r := ui.Row().Style(s.Padding(8, 12), s.Gap(10), s.Align(s.Center), s.Radius(6),
					s.Background(s.Palette.SurfaceHover), s.Cursor(s.CursorPointer)).
					OnClick(func() {
						if u.thread != 0 {
							a.list.opened.Set(u.thread)
							a.openThread(u.Account, u.thread, u.mailbox)
						}
					})
				r.Label(subject(u.Subject))
				r.Children(func() {
					ui.Icon(iconBell).Style(rowIcon, s.TextColor(s.Palette.Warning))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(subject(u.Subject)).Style(s.SingleLine(true), s.FontWeight(600), s.TextColor(s.Palette.Text))
						ui.Text(locales.FollowupNoReply(daysSince(u.Sent, time.Now()))).Style(rowFigure)
					})
					kit.IconButton("dismiss", iconClose, locales.FollowupDismiss(), "").OnClick(func() { a.dropReminder(u.MessageID) })
				})
			})
		})
	})
}
