package app

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

func TestMute(t *testing.T) {
	h := newHarness(t, false)
	var shown []mygo.NotificationOptions
	h.showNotification = func(o mygo.NotificationOptions) { shown = append(shown, o) }
	last, _ := h.store.LastMessage()
	go h.runNotifier(last)
	defer close(h.notifyKick)
	h.store.OnChange(func(store.Change) { h.kickNotifier() })

	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyM)
	h.settle()
	if len(h.settings.Muted) != 1 || len(h.settings.Muted[0].MessageIDs) == 0 || !h.tt.HasText("已静音会话") {
		t.Fatalf("muted %+v: %q", h.settings.Muted, h.tt.Texts())
	}
	archive := h.box("Archive").ID
	ops, _ := h.store.DueOps("a", time.Now().Add(undoWindow))
	if !slices.ContainsFunc(ops, func(op store.Op) bool { return op.Kind == store.OpMove && op.Dest == archive }) {
		t.Fatalf("ops %+v", ops)
	}
	// Undo takes the mute back with the move.
	h.tt.Key(0, ui.KeyZ)
	h.settle()
	if len(h.settings.Muted) != 0 {
		t.Fatalf("still muted: %+v", h.settings.Muted)
	}
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyM)
	h.settle()
	h.settings.Muted[0].At = time.Now().Add(-time.Minute)
	ops, _ = h.store.DueOps("a", time.Now().Add(undoWindow))
	h.store.FinishOps("a", ops, true)

	// Later mail of the thread goes to the archive, quietly; mail to the
	// user alone comes in.
	inbox := h.box("INBOX").ID
	me := store.Address{Addr: "me@example.org"}
	h.store.AddMessages([]store.Message{
		{Account: "a", Mailbox: inbox, UID: 20, MessageID: "w7", InReplyTo: "w3", Subject: "Re: 本周周报",
			From: store.Address{Name: "林晓", Addr: "lin@example.com"}, Recipients: store.Recipients{To: []store.Address{me, {Addr: "team@example.com"}}}, Date: time.Now()},
		{Account: "a", Mailbox: inbox, UID: 21, MessageID: "w8", References: []string{"w1"}, Subject: "Re: 本周周报",
			From: store.Address{Name: "林晓", Addr: "lin@example.com"}, Recipients: store.Recipients{To: []store.Address{me}}, Date: time.Now()},
	})
	h.reload()
	h.settle()
	// On a busy machine the pass that archives can outlast settle.
	for range 20 {
		if ops, _ = h.store.DueOps("a", time.Now()); len(ops) > 0 {
			break
		}
		h.settle()
	}
	if len(ops) != 1 || ops[0].Dest != archive {
		t.Fatalf("ops %+v", ops)
	}
	if m, _, _ := h.store.Message(ops[0].Message); m.MessageID != "w7" {
		t.Errorf("moved %s", m.MessageID)
	}
	if len(shown) != 1 || shown[0].Title != "林晓" {
		t.Errorf("shown %+v", shown)
	}

	// The thread opened tells it is muted.
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: archive, UID: 30, MessageID: "w3", Subject: "Re: 本周周报",
		From: store.Address{Name: "林晓", Addr: "lin@example.com"}, Date: time.Now().Add(-time.Hour), Flags: store.Seen}})
	h.choose("m" + itoa(archive))
	h.settle()
	h.tt.Click("我, 林晓")
	h.settle()
	if !h.tt.HasText("已静音。此会话的新邮件将直接归档，仅发送给本人的除外。") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.shot(t, "muted")
	h.tt.Click("取消静音")
	h.settle()
	if len(h.settings.Muted) != 0 || h.tt.HasText("取消静音") {
		t.Errorf("muted %+v", h.settings.Muted)
	}
}
