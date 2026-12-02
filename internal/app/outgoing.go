package app

import (
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"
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
				later := !it.Sent && time.Until(it.Due) > a.undoSend()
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
					if it.Stuck && kit.Button(c.Key("retry"), "重试").Clicked() {
						it.Stuck, it.Err = false, ""
						a.outbox.Save(it)
						a.loadOutbox()
						a.kickSender()
					}
					if later && kit.Button(c.Key("now"), "立即发送").Clicked() {
						it.Due = time.Time{}
						a.outbox.Save(it)
						a.loadOutbox()
						a.kickSender()
					}
					if !it.Sent && kit.Button(c.Key("unsend"), "取消发送").Tooltip("放回草稿，可以接着改").Clicked() {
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
