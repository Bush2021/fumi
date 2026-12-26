package app

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

func TestNotifyImportant(t *testing.T) {
	h := newHarness(t, false)
	h.settings.Categories = nil
	var shown []mygo.NotificationOptions
	h.showNotification = func(o mygo.NotificationOptions) { shown = append(shown, o) }
	last, _ := h.store.LastMessage()
	go h.runNotifier(last)
	defer close(h.notifyKick)
	h.store.OnChange(func(store.Change) { h.kickNotifier() })
	inbox := h.box("INBOX").ID
	if err := h.store.AddMessages([]store.Message{
		{Account: "a", Mailbox: inbox, UID: 10, MessageID: "w4", References: []string{"w1"}, Subject: "Re: 本周周报",
			From: store.Address{Name: "林晓", Addr: "lin@example.com"}, Date: time.Now().Add(-time.Minute)},
		{Account: "a", Mailbox: inbox, UID: 11, MessageID: "n9", Subject: "Sale", Kind: store.KindBulk,
			From: store.Address{Name: "Shop", Addr: "news@shop.example"}, Date: time.Now()},
		{Account: "a", Mailbox: inbox, UID: 12, MessageID: "o9", Subject: "Old", References: []string{"w1"},
			From: store.Address{Name: "林晓", Addr: "lin@example.com"}, Date: time.Now().Add(-72 * time.Hour)},
	}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if len(shown) != 1 || shown[0].Title != "林晓" || shown[0].Body != "Re: 本周周报" || !strings.HasPrefix(shown[0].ID, "thread/") {
		t.Fatalf("shown %+v", shown)
	}
	// Clicked as it starts Fumi, before the mailboxes are read, it opens the
	// thread once they are.
	h.choose("m" + strconv.FormatInt(h.box("Archive").ID, 10))
	h.settle()
	boxes := h.boxes.Peek()
	h.boxes.Set(map[string][]store.Mailbox{})
	h.OpenNotification(shown[0].ID)
	if h.revealing == nil {
		t.Fatal("the click was lost")
	}
	h.boxes.Set(boxes)
	h.reload()
	h.settle()
	if !h.tt.HasText("林晓, 我") || h.reader.thread.Peek() == 0 || h.list.chosen.Peek() != h.reader.thread.Peek() {
		t.Fatalf("not opened: chosen %d threads %v reader %d want %d", h.list.chosen.Peek(), h.list.threads.Peek(), h.reader.thread.Peek(), h.list.want)
	}
	// What an engine finds of before it started is not news.
	h.notifyFrom["a"] = time.Now()
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: inbox, UID: 14, MessageID: "w6", References: []string{"w1"},
		Subject: "Re: 本周周报", From: store.Address{Name: "林晓", Addr: "lin@example.com"}, Date: time.Now().Add(-time.Hour)}})
	h.settle()
	if len(shown) != 1 {
		t.Errorf("old mail of a first sync told: %+v", shown)
	}
	delete(h.notifyFrom, "a")

	// Quiet, it shows none.
	h.settings.Quiet = true
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: inbox, UID: 13, MessageID: "w5", References: []string{"w1"},
		Subject: "Re: 本周周报", From: store.Address{Name: "林晓", Addr: "lin@example.com"}, Date: time.Now()}})
	h.settle()
	if len(shown) != 1 {
		t.Errorf("quiet, shown %+v", shown)
	}
}

// A notification's buttons act on its conversation wherever the list is,
// and leave what the user chose there and has open as it is.
func TestNotificationActions(t *testing.T) {
	h := newHarness(t, false)
	var shown []mygo.NotificationOptions
	h.showNotification = func(o mygo.NotificationOptions) { shown = append(shown, o) }
	last, _ := h.store.LastMessage()
	inbox, archive := h.box("INBOX").ID, h.box("Archive").ID
	arrive := func(uid uint32, id string, refs ...string) string {
		t.Helper()
		if err := h.store.AddMessages([]store.Message{{Account: "a", Mailbox: inbox, UID: uid, MessageID: id, References: refs, Subject: "Re: 本周周报",
			From: store.Address{Name: "林晓", Addr: "lin@example.com"}, Date: time.Now().Add(-time.Minute)}}); err != nil {
			t.Fatal(err)
		}
		got, err := h.store.Arrivals(last, 50)
		if err != nil {
			t.Fatal(err)
		}
		last, _ = h.store.LastMessage()
		shown = nil
		h.notify(got)
		if len(shown) != 1 || !slices.Equal(shown[0].Actions, []mygo.NotificationAction{{ID: "archive", Title: "归档"}, {ID: "read", Title: "标为已读"}}) {
			t.Fatalf("shown %+v", shown)
		}
		return shown[0].ID
	}
	due := func() []store.Op {
		t.Helper()
		ops, err := h.store.DueOps("a", time.Now().Add(undoWindow))
		if err != nil {
			t.Fatal(err)
		}
		return ops
	}

	id := arrive(10, "w4", "w1")
	h.reload()
	h.settle()
	h.tt.Click("Fastmail")
	h.settle()
	open := h.reader.thread.Peek()
	checked := h.list.threads.Peek()[2:]
	h.list.checking.Set(true)
	h.list.picks.Replace(checked...)
	h.settle()

	if !h.ActOnNotification(id, "read") {
		t.Fatal("not known")
	}
	h.settle()
	ops := due()
	if len(ops) == 0 || slices.ContainsFunc(ops, func(op store.Op) bool { return op.Kind != store.OpFlag || op.Flag != store.Seen || !op.Set }) {
		t.Fatalf("read: %+v", ops)
	}
	h.store.FinishOps("a", ops, true)

	id = arrive(11, "w5", "w1")
	h.ActOnNotification(id, "archive")
	h.settle()
	ops = due()
	if len(ops) != 4 || slices.ContainsFunc(ops, func(op store.Op) bool { return op.Kind != store.OpMove || op.Dest != archive }) {
		t.Fatalf("archive: %+v", ops)
	}
	if h.reader.thread.Peek() != open || h.list.picks.Len() != len(checked) {
		t.Errorf("open %d not %d, %d checked not %d", h.reader.thread.Peek(), open, h.list.picks.Len(), len(checked))
	}
	if !h.tt.HasText("已归档会话") || h.tt.HasText("林晓, 我") {
		t.Errorf("%q", h.tt.Texts())
	}
	h.shot(t, "notification-archived")
	h.tt.Key(0, ui.KeyZ)
	h.settle()
	if ops := due(); len(ops) != 0 {
		t.Errorf("not taken back: %+v", ops)
	}

	// A later message joins its thread to an older one.
	id = arrive(12, "x1")
	if err := h.store.AddMessages([]store.Message{{Account: "a", Mailbox: inbox, UID: 13, MessageID: "x2", References: []string{"n1", "x1"},
		From: store.Address{Addr: "lin@example.com"}, Date: time.Now(), Flags: store.Seen}}); err != nil {
		t.Fatal(err)
	}
	h.ActOnNotification(id, "archive")
	h.settle()
	if ops := due(); len(ops) != 3 {
		t.Errorf("joined: %+v", ops)
	}
	h.store.FinishOps("a", due(), true)

	// One of an earlier run is for the window to open: its numbers may name
	// other mail in a cache made anew.
	for _, id := range []string{id, navOutbox, "thread/1/1"} {
		if h.ActOnNotification(id, "archive") {
			t.Errorf("%s acted", id)
		}
	}
	h.settle()
	if ops := due(); len(ops) != 0 {
		t.Errorf("acted: %+v", ops)
	}
}
