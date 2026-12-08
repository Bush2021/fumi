package app

import (
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/locales"
)

const navOutbox = "outbox"

// outboxRow is what a row of the outbox is made of: a row is made again
// as its message's state changes.
type outboxRow struct {
	id    string
	sent  bool
	stuck bool
	err   string
	due   int64
}

// outboxPage lists what is being sent, and why what failed did.
func (a *App) outboxPage() {
	kit.NarrowPage(func() {
		kit.Title(locales.OutgoingTitle())
		ui.Show(func() bool { return len(a.outgoing.Get()) == 0 }, func() {
			kit.Empty(iconSend, locales.OutgoingEmpty(), "", nil)
		}, func() {
			kit.Panel(func() {
				ui.For(a.outgoing, func(it mailout.Item) outboxRow {
					return outboxRow{it.ID, it.Sent, it.Stuck, it.Err, it.Due.UnixNano()}
				}, a.outboxItem)
			})
		})
	})
}

// outboxItem is the row of a message of the outbox.
func (a *App) outboxItem(it mailout.Item) {
	state := locales.OutgoingSending()
	later := !it.Sent && time.Until(it.Due) > a.undoSend()
	switch {
	case later:
		state = locales.OutgoingScheduled(scheduleText(it.Due, time.Now()))
	case it.Stuck:
		state = locales.OutgoingNotSent(it.Err)
	case it.Sent:
		state = locales.OutgoingSavingToSent()
	case it.Err != "":
		state = locales.OutgoingWillRetry(it.Err)
	}
	subject := it.Subject
	if subject == "" {
		subject = locales.NoSubject()
	}
	row := kit.SettingRow(subject, locales.OutgoingDetail(strings.Join(it.Rcpt, locales.ComposeListSeparator()), state), func() {
		if it.Stuck {
			kit.Button(locales.OutgoingRetry()).Key("retry").OnClick(func() {
				it.Stuck, it.Err = false, ""
				a.outbox.Save(it)
				a.loadOutbox()
				a.kickSender()
			})
		}
		if later {
			kit.Button(locales.OutgoingSendNow()).Key("now").OnClick(func() {
				it.Due = time.Time{}
				a.outbox.Save(it)
				a.loadOutbox()
				a.kickSender()
			})
		}
		if !it.Sent {
			kit.Button(locales.OutgoingCancelSend()).Key("unsend").Tooltip(locales.OutgoingCancelSendTip()).OnClick(func() { a.unsend(it.ID) })
		}
	}).Key(it.ID)
	if it.Stuck {
		row.Style(s.TextColor(s.Palette.Danger))
	}
}
