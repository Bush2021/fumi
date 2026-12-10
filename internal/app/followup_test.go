package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
)

func TestReplyReminder(t *testing.T) {
	h := newHarness(t, false)
	var shown []mygo.NotificationOptions
	h.showNotification = func(o mygo.NotificationOptions) { shown = append(shown, o) }
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyR)
	h.settle()
	h.tt.Type("好的，周五前给你")
	h.settle()
	cm := h.inline.Peek()
	h.tt.Click("无回复时提醒")
	h.tt.Frame()
	h.shot(t, "remind-menu")
	if err := h.tt.ChooseMenuItem("3 天后"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Menu())
	}
	h.settle()
	h.shot(t, "remind-on")
	h.tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
	if len(h.settings.Reminders) != 1 {
		t.Fatalf("reminders %+v", h.settings.Reminders)
	}
	r := h.settings.Reminders[0]
	if r.MessageID != cm.messageID || r.MessageID == "" || !r.Due.Equal(r.Sent.AddDate(0, 0, 3)) || r.Subject != "Re: 本周周报" {
		t.Fatalf("reminder %+v", r)
	}

	// The copy in Sent arrives, and three days pass with no reply.
	sent := h.box("Sent")
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: sent.ID, UID: 50, MessageID: r.MessageID, InReplyTo: "w3",
		Subject: r.Subject, From: store.Address{Addr: "me@example.org"}, Date: time.Now().Add(-time.Minute), Flags: store.Seen}})
	h.settings.Reminders[0].Sent = time.Now().Add(-72 * time.Hour)
	h.settings.Reminders[0].Due = time.Now().Add(-time.Minute)
	h.choose("m" + itoa(h.box("INBOX").ID))
	h.reload()
	h.settle()
	if !h.tt.HasText("已发送 3 天，尚无回复") {
		t.Fatalf("%q", h.tt.Texts())
	}
	if len(shown) != 1 || shown[0].Body != "Re: 本周周报" || shown[0].ID == "" {
		t.Fatalf("shown %+v", shown)
	}
	h.shot(t, "no-reply")
	h.reload()
	h.settle()
	if len(shown) != 1 {
		t.Errorf("told again: %+v", shown)
	}
	h.tt.Click("Re: 本周周报")
	h.settle()
	if h.reader.thread.Peek() == 0 {
		t.Errorf("the thread did not open")
	}

	// A reply ends it, whatever its thread.
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: h.box("INBOX").ID, UID: 51, MessageID: "lin-2", InReplyTo: r.MessageID,
		Subject: "Re: 本周周报", From: store.Address{Name: "林晓", Addr: "lin@example.com"}, Date: time.Now()}})
	h.reload()
	h.settle()
	if len(h.settings.Reminders) != 0 || h.tt.HasText("已发送 3 天，尚无回复") {
		t.Errorf("reminders %+v: %q", h.settings.Reminders, h.tt.Texts())
	}
}

func TestReminderDismiss(t *testing.T) {
	h := newHarness(t, false)
	h.settings.Reminders = []config.Reminder{{Account: "a", MessageID: "gone@x", Subject: "报价", Sent: time.Now().Add(-48 * time.Hour), Due: time.Now().Add(-time.Hour), Told: true}}
	h.reload()
	h.settle()
	if !h.tt.HasText("已发送 2 天，尚无回复") {
		t.Fatalf("%q", h.tt.Texts())
	}
	// Another mailbox does not show it.
	h.choose("m" + itoa(h.box("Archive").ID))
	h.settle()
	if h.tt.HasText("报价") {
		t.Errorf("shown in the archive: %q", h.tt.Texts())
	}
	h.choose("m" + itoa(h.box("INBOX").ID))
	h.settle()
	if err := h.tt.Click("不再提醒"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.settle()
	if len(h.settings.Reminders) != 0 || h.tt.HasText("报价") {
		t.Errorf("reminders %+v: %q", h.settings.Reminders, h.tt.Texts())
	}
}
