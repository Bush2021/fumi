package app

import (
	"testing"
	"time"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
)

func TestUnsnooze(t *testing.T) {
	h := newHarness(t, false)
	boxes, _ := h.store.Mailboxes("a")
	h.store.SetMailboxes("a", append(boxes, store.Mailbox{Name: snoozeName}))
	h.reload()
	h.settle()
	box := h.box(snoozeName)
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: box.ID, UID: 1, MessageID: "s1", Subject: "发票",
		From: store.Address{Name: "Stripe", Addr: "billing@stripe.com"}, Date: time.Now().Add(-time.Hour), Flags: store.Seen}})
	until := time.Now().Add(24 * time.Hour)
	h.settings.Snoozed = []config.Snooze{{Account: "a", MessageIDs: []string{"s1"}, Until: until}}
	h.reload()
	h.settle()
	h.choose("m" + itoa(box.ID))
	h.settle()
	h.tt.Click("Stripe")
	h.settle()
	h.shot(t, "unsnooze")
	if err := h.tt.Click("取消稍后处理"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.settle()
	if len(h.settings.Snoozed) != 0 {
		t.Fatalf("still snoozed: %+v", h.settings.Snoozed)
	}
	ops, _ := h.store.DueOps("a", time.Now().Add(undoWindow))
	if len(ops) != 1 || ops[0].Kind != store.OpMove || ops[0].Dest != h.box("INBOX").ID {
		t.Fatalf("ops %+v", ops)
	}
	if !h.tt.HasText("已将会话移回收件箱") {
		t.Fatalf("%q", h.tt.Texts())
	}
	// Undo puts the snooze back with the thread.
	h.tt.Click("撤销")
	h.settle()
	if len(h.settings.Snoozed) != 1 || !h.settings.Snoozed[0].Until.Equal(until) {
		t.Errorf("snoozed %+v", h.settings.Snoozed)
	}
	if ops, _ := h.store.DueOps("a", time.Now().Add(undoWindow)); len(ops) != 0 {
		t.Errorf("ops %+v", ops)
	}
}
