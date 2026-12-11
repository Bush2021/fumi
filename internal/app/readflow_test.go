package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

// filter chooses a filter from the list's filter menu.
func (h *harness) filter(t *testing.T, name string) {
	t.Helper()
	h.tt.Click("筛选")
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem(name); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Menu())
	}
	h.settle()
}

func TestListFilter(t *testing.T) {
	h := newHarness(t, false)
	h.filter(t, "未读")
	if !h.tt.HasText("GitHub") || !h.tt.HasText("本周周报") || h.tt.HasText("Fastmail") || h.tt.HasText("Golang Weekly") {
		t.Fatalf("unread: %q", h.tt.Texts())
	}
	h.shot(t, "filter-unread")
	// The thread opened stays, read, while it shows.
	h.tt.Click("GitHub")
	h.settle()
	if !h.tt.HasText("[Bush2021/fumi] Add the reader (#12)") || h.flags(t, "INBOX")["g1"]&store.Seen == 0 {
		t.Fatalf("the thread open left: %q", h.tt.Texts())
	}
	h.filter(t, "已加星标")
	if !h.tt.HasText("Fastmail") || h.tt.HasText("Golang Weekly") || h.tt.HasText("本周周报") {
		t.Fatalf("starred: %q", h.tt.Texts())
	}
	h.filter(t, "有附件")
	if !h.tt.HasText("Fastmail") || h.tt.HasText("本周周报") {
		t.Fatalf("attachments: %q", h.tt.Texts())
	}
	// Each mailbox keeps its own; one that matches nothing says so.
	h.choose("m" + itoa(h.box("Sent").ID))
	h.settle()
	h.filter(t, "未读")
	if !h.tt.HasText("没有符合筛选条件的邮件") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.shot(t, "filter-empty")
	h.tt.Click("显示全部")
	h.settle()
	if !h.tt.HasText("Re: 本周周报") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.choose("m" + itoa(h.box("INBOX").ID))
	h.settle()
	if h.list.source().filter != store.FilterAttachments || h.tt.HasText("Golang Weekly") {
		t.Errorf("the inbox's filter %v: %q", h.list.source().filter, h.tt.Texts())
	}
}

func TestReadDelay(t *testing.T) {
	h := newHarness(t, false)
	h.settings.ReadAfter = 5
	h.tt.Click("林晓, 我")
	h.settle()
	if h.flags(t, "INBOX")["w3"]&store.Seen != 0 {
		t.Fatal("read at once")
	}
	// Left before its time, it stays unread.
	h.tt.Click("GitHub")
	h.settle()
	h.tt.Advance(10 * time.Second)
	h.settle()
	if h.flags(t, "INBOX")["w3"]&store.Seen != 0 || h.flags(t, "INBOX")["g1"]&store.Seen == 0 {
		t.Fatalf("flags %v", h.flags(t, "INBOX"))
	}
}

func TestReadNever(t *testing.T) {
	h := newHarness(t, false)
	h.settings.ReadAfter = -1
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Advance(time.Minute)
	h.settle()
	if h.flags(t, "INBOX")["w3"]&store.Seen != 0 {
		t.Fatal("read")
	}
	// A reply tells it was read.
	h.tt.Key(0, ui.KeyR)
	h.settle()
	if h.flags(t, "INBOX")["w3"]&store.Seen == 0 {
		t.Fatal("unread after a reply")
	}
}
