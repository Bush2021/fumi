package app

import (
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/locales"
)

const navOutbox = "outbox"

// outboxPage lists what is being sent, and why what failed did.
func (a *App) outboxPage(c *ui.Context) {
	t := c.Theme()
	kit.NarrowPage(c, func() {
		kit.Title(c, locales.OutgoingTitle())
		if len(a.outgoing) == 0 {
			kit.Empty(c, iconSend, locales.OutgoingEmpty(), "", nil)
			return
		}
		kit.Panel(c, func() {
			for _, it := range a.outgoing {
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
				id := it.ID
				row := kit.SettingRow(c.Key(id), subject, locales.OutgoingDetail(strings.Join(it.Rcpt, locales.ComposeListSeparator()), state), func() {
					if it.Stuck && kit.Button(c.Key("retry"), locales.OutgoingRetry()).Clicked() {
						it.Stuck, it.Err = false, ""
						a.outbox.Save(it)
						a.loadOutbox()
						a.kickSender()
					}
					if later && kit.Button(c.Key("now"), locales.OutgoingSendNow()).Clicked() {
						it.Due = time.Time{}
						a.outbox.Save(it)
						a.loadOutbox()
						a.kickSender()
					}
					if !it.Sent && kit.Button(c.Key("unsend"), locales.OutgoingCancelSend()).Tooltip(locales.OutgoingCancelSendTip()).Clicked() {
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
