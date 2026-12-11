package app

import (
	"slices"
	"testing"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"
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
