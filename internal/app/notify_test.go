package app

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"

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
