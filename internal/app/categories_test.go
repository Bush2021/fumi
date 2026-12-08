package app

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

func TestOneInbox(t *testing.T) {
	h := newHarness(t, false)
	h.settings.Categories = nil
	h.nav.Set(navSettings)
	h.settle()
	h.shot(t, "settings-tabs")
	// The switch is at the end of the row its label starts.
	r, ok := h.tt.Find("收件箱分类")
	if !ok {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.tt.ClickAt(ui.Point{X: 1214, Y: r.Y + r.H})
	h.settle()
	if !h.settings.OneInbox || h.tt.HasText("只通知「重要」里的新邮件。") {
		t.Fatalf("one inbox %v: %q", h.settings.OneInbox, h.tt.Texts())
	}
	h.choose("m" + itoa(h.box("INBOX").ID))
	h.settle()
	for _, s := range []string{"林晓, 我", "GitHub", "Golang Weekly", "Fastmail"} {
		if !h.tt.HasText(s) {
			t.Errorf("no %s: %q", s, h.tt.Texts())
		}
	}
	if h.tt.HasText("订阅") {
		t.Errorf("tabs show: %q", h.tt.Texts())
	}
	if n := h.box("INBOX").Unread; n != 2 {
		t.Errorf("the badge counts %d, not every unread thread", n)
	}
	h.shot(t, "one-inbox")
	h.tt.RightClick("Fastmail")
	h.tt.Frame()
	if menu := h.tt.Menu(); slices.Contains(menu, "归类到") {
		t.Errorf("menu %q", menu)
	}
}

func TestCategories(t *testing.T) {
	h := newHarness(t, false)
	h.settings.Categories = nil
	h.reload()
	h.settle()
	// 林晓 is written to and Fastmail is a person; GitHub is a machine; the
	// weekly is a list.
	if !h.tt.HasText("林晓, 我") || !h.tt.HasText("Fastmail") || h.tt.HasText("GitHub") || !h.tt.HasText("通知 1") {
		t.Fatalf("important %q", h.tt.Texts())
	}
	if n := h.box("INBOX").Unread; n != 1 {
		t.Errorf("the badge counts %d, not the unread of 重要", n)
	}
	h.shot(t, "tabs")
	for _, c := range []struct{ tab, shows string }{{"通知 1", "GitHub"}, {"订阅", "Golang Weekly"}, {"其他", "这里没有邮件"}} {
		if err := h.tt.Click(c.tab); err != nil {
			t.Fatal(err)
		}
		h.settle()
		if !h.tt.HasText(c.shows) || h.tt.HasText("林晓, 我") {
			t.Fatalf("%s: %q", c.tab, h.tt.Texts())
		}
	}
	// Fastmail goes to 其他, and stays there.
	h.showTab(store.Important)
	h.settle()
	if err := h.tt.RightClick("Fastmail"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem("归类到", "其他"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.tt.HasText("Fastmail") || h.settings.Categories["billing@fastmail.com"] != "other" {
		t.Fatalf("%q %v", h.tt.Texts(), h.settings.Categories)
	}
	h.showTab(store.Other)
	h.settle()
	if !h.tt.HasText("Fastmail") {
		t.Fatalf("%q", h.tt.Texts())
	}
}
