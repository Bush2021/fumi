package app

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

func TestBlock(t *testing.T) {
	h := newHarness(t, false)
	h.fake()
	h.tt.Click("Fastmail")
	h.settle()
	h.tt.Click("更多操作")
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem("屏蔽 Fastmail…"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Menu())
	}
	h.settle()
	if !h.tt.HasText("屏蔽 Fastmail？") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.shot(t, "block")
	h.tt.Click("屏蔽")
	h.settle()
	junk := h.box("Junk").ID
	moves := func() int {
		ops, _ := h.store.DueOps("a", time.Now())
		n := 0
		for _, op := range ops {
			if op.Kind == store.OpMove && op.Dest == junk {
				n++
			}
		}
		return n
	}
	if !slices.Equal(h.settings.Blocked, []string{"billing@fastmail.com"}) || moves() != 1 || h.tt.HasText("Your November invoice") {
		t.Fatalf("blocked %q, %d moves, %q", h.settings.Blocked, moves(), h.tt.Texts())
	}
	// New mail of the sender goes too.
	if err := h.store.AddMessages([]store.Message{{Account: "a", Mailbox: h.box("INBOX").ID, UID: 99, MessageID: "fm2", Subject: "Your December invoice",
		From: store.Address{Name: "Fastmail", Addr: "Billing@Fastmail.com"}, Date: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if moves() != 2 || h.tt.HasText("Your December invoice") {
		t.Fatalf("%d moves, %q", moves(), h.tt.Texts())
	}
	h.nav.Set(navSettings)
	h.settle()
	if !h.tt.HasText("billing@fastmail.com") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.shot(t, "settings-blocked")
	h.tt.Scroll(ui.Point{X: 800, Y: 400}, 0, 400)
	h.tt.Click("取消屏蔽")
	h.settle()
	if len(h.settings.Blocked) != 0 || h.tt.HasText("已屏蔽的发件人") {
		t.Errorf("%q %q", h.settings.Blocked, h.tt.Texts())
	}
}
