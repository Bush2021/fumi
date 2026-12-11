package app

import (
	"slices"
	"testing"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

// apartTester opens the thread of a subject in a window apart.
func (h *harness) apartTester(t *testing.T, subject string) (*threadWin, *ui.Tester, func()) {
	t.Helper()
	var thread int64
	for _, id := range h.list.threads.Peek() {
		if h.list.rowOf(id).Subject == subject {
			thread = id
		}
	}
	if thread == 0 {
		t.Fatalf("no thread %q", subject)
	}
	tw := h.newApart("a", thread, h.box("INBOX").ID)
	tw.unread = true // as openApart leaves it
	h.settle()
	tt := ui.NewTesterWith(func() {
		kit.Apply()
		h.apartView(tw)
	}, 820, 760, ui.TesterOptions{})
	settle := func() {
		h.settle()
		tt.Advance(time.Second)
		tt.Frame()
	}
	settle()
	return tw, tt, settle
}

// Blocking a sender from a window apart asks there, of that sender.
func TestApartBlock(t *testing.T) {
	h := newHarness(t, false)
	_, tt, settle := h.apartTester(t, "Your November invoice")
	tt.Click("更多操作")
	tt.Frame()
	if err := tt.ChooseMenuItem("屏蔽 Fastmail…"); err != nil {
		t.Fatalf("%v: %q", err, tt.Menu())
	}
	settle()
	if !tt.HasText("屏蔽 Fastmail？") || h.tt.HasText("屏蔽 Fastmail？") {
		t.Fatalf("apart %q, main %q", tt.Texts(), h.tt.Texts())
	}
	tt.Click("屏蔽")
	settle()
	if !slices.Equal(h.settings.Blocked, []string{"billing@fastmail.com"}) {
		t.Errorf("blocked %q", h.settings.Blocked)
	}
}

// A window apart marks its thread read after the user's wait, timed by
// its own window, and leaves the main window's wait and thread alone.
func TestApartReadDelay(t *testing.T) {
	h := newHarness(t, false)
	h.settings.ReadAfter = 5
	tw, tt, settle := h.apartTester(t, "本周周报")
	if tw.r.reading == nil || h.flags(t, "INBOX")["w3"]&store.Seen != 0 {
		t.Fatal("read at once")
	}
	h.tt.Click("GitHub")
	h.settle()
	if h.reader.reading == nil || tw.r.reading == nil {
		t.Fatalf("waits: main %v, apart %v", h.reader.reading != nil, tw.r.reading != nil)
	}
	tt.Advance(4 * time.Second)
	settle()
	if h.flags(t, "INBOX")["w3"]&store.Seen == 0 {
		t.Error("not read after the wait")
	}
	for _, m := range tw.r.msgs.Peek() {
		if m.Flags&store.Seen == 0 {
			t.Errorf("unread apart: %s", m.MessageID)
		}
	}
	if h.reader.reading == nil {
		t.Error("the main window's wait stopped")
	}
	for _, m := range h.reader.msgs.Peek() {
		if m.Flags&store.Seen != 0 && m.MessageID == "g1" {
			t.Error("the main window's thread shows read")
		}
	}
}

// Answering a thread apart marks it read at once, and leaves the main
// window's wait alone.
func TestApartReply(t *testing.T) {
	h := newHarness(t, false)
	h.settings.ReadAfter = 5
	tw, _, settle := h.apartTester(t, "本周周报")
	h.tt.Click("GitHub")
	h.settle()
	h.readAnswered(tw.r, "a")
	settle()
	if h.flags(t, "INBOX")["w3"]&store.Seen == 0 {
		t.Error("answered, not read")
	}
	if h.reader.reading == nil {
		t.Error("the main window's wait stopped")
	}
}
