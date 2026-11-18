package app

import (
	"testing"

	"github.com/Bush2021/fumi/internal/store"
)

func TestCategories(t *testing.T) {
	h := newHarness(t, false)
	h.settings.Categories = nil
	h.reload()
	h.settle()
	// 林晓 is written to; GitHub is a machine; the weekly is a list; Fastmail
	// is a stranger.
	if !h.tt.HasText("林晓, 我") || h.tt.HasText("GitHub") || !h.tt.HasText("通知 1") {
		t.Fatalf("important %q", h.tt.Texts())
	}
	if n := h.box("INBOX").Unread; n != 1 {
		t.Errorf("the badge counts %d, not the unread of 重要", n)
	}
	h.shot(t, "tabs")
	for _, c := range []struct{ tab, shows string }{{"通知 1", "GitHub"}, {"订阅", "Golang Weekly"}, {"其他", "Fastmail"}} {
		if err := h.tt.Click(c.tab); err != nil {
			t.Fatal(err)
		}
		h.settle()
		if !h.tt.HasText(c.shows) || h.tt.HasText("林晓, 我") {
			t.Fatalf("%s: %q", c.tab, h.tt.Texts())
		}
	}
	// Fastmail goes to 重要, and stays there.
	if err := h.tt.RightClick("Fastmail"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem("归类到", "重要"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.tt.HasText("Fastmail") || h.settings.Categories["billing@fastmail.com"] != "important" {
		t.Fatalf("%q %v", h.tt.Texts(), h.settings.Categories)
	}
	h.showTab(store.Important)
	h.settle()
	if !h.tt.HasText("Fastmail") {
		t.Fatalf("%q", h.tt.Texts())
	}
}
