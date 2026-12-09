package app

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"github.com/Bush2021/fumi/internal/store"
)

func itoa(i int64) string { return strconv.FormatInt(i, 10) }

func TestSnoozeTimes(t *testing.T) {
	loc := time.Local
	for _, c := range []struct {
		now  time.Time
		want []string
	}{
		// Wednesday afternoon: this evening, tomorrow, Saturday, Monday.
		{time.Date(2026, 11, 25, 14, 0, 0, 0, loc), []string{"11-25 18", "11-26 08", "11-28 08", "11-30 08"}},
		// Friday evening: tomorrow is Saturday.
		{time.Date(2026, 11, 27, 19, 0, 0, 0, loc), []string{"11-28 08", "11-30 08"}},
		// Sunday: tomorrow is Monday.
		{time.Date(2026, 11, 29, 9, 0, 0, 0, loc), []string{"11-29 18", "11-30 08"}},
	} {
		var got []string
		for _, t := range snoozeTimes(c.now) {
			got = append(got, t.Format("01-02 15"))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%v: %q, want %q", c.now, got, c.want)
		}
	}
}

func TestSnooze(t *testing.T) {
	h := newHarness(t, false)
	f := h.fake()
	f.created = func(parent int64, name string) {
		boxes, _ := h.store.Mailboxes("a")
		h.store.SetMailboxes("a", append(boxes, store.Mailbox{Name: name}))
	}
	var shown []mygo.NotificationOptions
	h.showNotification = func(o mygo.NotificationOptions) { shown = append(shown, o) }
	h.tt.Click("林晓, 我")
	h.settle()
	if err := h.tt.Click("稍后处理"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.tt.Frame()
	menu := h.tt.Menu()
	if len(menu) < 3 || menu[len(menu)-1] != "选择时间…" {
		t.Fatalf("menu %q", menu)
	}
	h.shot(t, "snooze-menu")
	if err := h.tt.ChooseMenuItem(menu[0]); err != nil {
		t.Fatal(err)
	}
	h.settle()
	box, ok := h.snoozeBox("a")
	if !ok || len(f.boxes) != 1 || f.boxes[0] != "create 0 Snoozed" {
		t.Fatalf("box %v %q", ok, f.boxes)
	}
	if len(h.settings.Snoozed) != 1 || !slices.Equal(h.settings.Snoozed[0].MessageIDs, []string{"w1", "w3"}) {
		t.Fatalf("snoozed %+v", h.settings.Snoozed)
	}
	if h.tt.HasText("本周周报") {
		t.Errorf("the thread is still listed: %q", h.tt.Texts())
	}
	h.shot(t, "snoozed")
	// The engine makes the moves: the copies arrive in Snoozed.
	ops, _ := h.store.DueOps("a", time.Now().Add(undoWindow))
	var moved []store.Message
	for _, op := range ops {
		if op.Kind == store.OpMove && op.Dest == box.ID {
			moved = append(moved, store.Message{Account: "a", Mailbox: box.ID, UID: uint32(100 + len(moved)), Subject: "本周周报",
				From: store.Address{Name: "林晓", Addr: "lin@example.com"}, Date: time.Now().Add(-time.Hour)})
		}
	}
	if len(moved) != 2 {
		t.Fatalf("ops %+v", ops)
	}
	moved[0].MessageID, moved[1].MessageID = "w1", "w3"
	h.store.FinishOps("a", ops, true)
	h.store.AddMessages(moved)
	h.settle()
	h.choose("m" + itoa(box.ID))
	h.settle()
	if !h.tt.HasText("本周周报") {
		t.Errorf("not in Snoozed: %q", h.tt.Texts())
	}
	if when := scheduleText(h.settings.Snoozed[0].Until, time.Now()); !h.tt.HasText(when) {
		t.Errorf("no %q: %q", when, h.tt.Texts())
	}
	h.shot(t, "snooze-box")

	// Its time comes.
	h.settings.Snoozed[0].Until = time.Now().Add(-time.Minute)
	h.reload()
	h.settle()
	if len(h.settings.Snoozed) != 0 {
		t.Errorf("still snoozed: %+v", h.settings.Snoozed)
	}
	ops, _ = h.store.DueOps("a", time.Now())
	moves, unread := 0, 0
	for _, op := range ops {
		switch {
		case op.Kind == store.OpMove && op.Dest == h.box("INBOX").ID:
			moves++
		case op.Kind == store.OpFlag && op.Flag == store.Seen && !op.Set:
			unread++
		}
	}
	if moves != 2 || unread != 1 {
		t.Errorf("%d moves, %d unread: %+v", moves, unread, ops)
	}
	if len(shown) != 1 || !strings.Contains(shown[0].Body, "本周周报") || !strings.HasPrefix(shown[0].ID, "thread/"+itoa(h.box("INBOX").ID)+"/") {
		t.Errorf("shown %+v", shown)
	}
}

// A message without a Message-ID stays: the wake-up could not find it.
func TestSnoozableNeedsMessageID(t *testing.T) {
	targets := []store.Target{{ID: 1, MessageID: "a@x"}, {ID: 2}}
	ops := snoozable([]store.Op{{Message: 1}, {Message: 2}}, targets)
	if len(ops) != 1 || ops[0].Message != 1 {
		t.Errorf("ops %+v", ops)
	}
}
