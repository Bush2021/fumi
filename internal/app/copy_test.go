package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

// Ctrl+C copies the subjects of the threads chosen, Ctrl+Shift+C what
// their rows say, and text typed is copied as text; a row's menu copies
// too, and copies nothing once its thread left the list.
func TestCopyRows(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("选择 [Bush2021/fumi] Add the reader (#12)")
	h.tt.Click("选择 Your November invoice")
	h.settle()
	h.tt.Key(ui.Cmd, ui.KeyC)
	if got := h.tt.Clipboard(); got != "[Bush2021/fumi] Add the reader (#12)\nYour November invoice" {
		t.Fatalf("Ctrl+C copied %q", got)
	}
	h.tt.Key(ui.Cmd|ui.Shift, ui.KeyC)
	got := h.tt.Clipboard()
	if !strings.HasPrefix(got, "主题：[Bush2021/fumi] Add the reader (#12)\n发件人：GitHub <notifications@github.com>\n日期：") ||
		!strings.Contains(got, "\n\n主题：Your November invoice\n发件人：Fastmail <billing@fastmail.com>\n") {
		t.Fatalf("Ctrl+Shift+C copied %q", got)
	}

	h.searchField.Focus()
	h.tt.Type("abc")
	h.tt.Key(ui.Cmd, ui.KeyA)
	h.tt.Key(ui.Cmd, ui.KeyC)
	if got := h.tt.Clipboard(); got != "abc" {
		t.Fatalf("Ctrl+C in the search field copied %q", got)
	}
	h.typed.Set("")
	h.applySearch()
	h.list.checkAll(false)
	h.settle()

	h.tt.RightClick("GitHub")
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem("复制发件人地址"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Menu())
	}
	if got := h.tt.Clipboard(); got != "notifications@github.com" {
		t.Fatalf("the menu copied %q", got)
	}

	h.tt.RightClick("Fastmail")
	h.tt.Frame()
	h.list.threads.Set(nil)
	if err := h.tt.ChooseMenuItem("复制主题"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Menu())
	}
	h.settle()
	if got := h.tt.Clipboard(); got != "notifications@github.com" || !h.tt.HasText("会话已不在列表中，未复制。") {
		t.Fatalf("copied %q of a thread gone: %q", got, h.tt.Texts())
	}
}

// Rows the list has not read, as those out of view after Select All, are
// read before they are copied.
func TestCopyUnreadRows(t *testing.T) {
	h := newHarness(t, false)
	h.settle()
	h.list.checkAll(true)
	threads := h.list.threads.Peek()
	for _, id := range threads {
		delete(h.list.rows, id)
	}
	h.tt.Key(ui.Cmd, ui.KeyC)
	h.settle()
	lines := strings.Split(h.tt.Clipboard(), "\n")
	if len(lines) != len(threads) || slices.Contains(lines, "") {
		t.Errorf("copied %q of %d threads", lines, len(threads))
	}
}

// A search or a filter changed again before the threads came keeps the
// threads chosen before both.
func TestRefineTwice(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("选择 [Bush2021/fumi] Add the reader (#12)")
	h.tt.Click("选择 Your November invoice")
	h.settle()
	want := h.list.picks.PeekKeys()
	h.setFilter(store.FilterStarred)
	h.setFilter(store.FilterNone)
	h.settle()
	if got := h.list.picks.PeekKeys(); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Errorf("chosen %v, want %v", got, want)
	}
}
