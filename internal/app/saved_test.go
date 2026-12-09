package app

import (
	"slices"
	"testing"
)

func TestSavedSearch(t *testing.T) {
	h := newHarness(t, false)
	q := "from:github OR from:fastmail"
	h.search(q)
	h.settle()
	if !h.tt.HasText("GitHub") || !h.tt.HasText("Fastmail") || h.tt.HasText("Golang Weekly") {
		t.Fatalf("%q", h.tt.Texts())
	}
	if err := h.tt.Click("保存搜索"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.settle()
	if len(h.settings.Searches) != 1 || h.settings.Searches[0].Query != q || h.tt.HasText("保存搜索") {
		t.Fatalf("searches %+v: %q", h.settings.Searches, h.tt.Texts())
	}
	if !h.tt.HasText("已保存的搜索") || h.savedUnread.Peek()[q] != 1 {
		t.Fatalf("unread %v: %q", h.savedUnread.Peek(), h.tt.Texts())
	}
	h.shot(t, "saved-search")

	// Chosen from the sidebar, it shows its threads under its name.
	h.choose("m" + itoa(h.box("INBOX").ID))
	h.settle()
	h.endSearch()
	h.settle()
	h.choose(navSaved + q)
	h.settle()
	if !h.tt.HasText("Fastmail") || h.tt.HasText("Golang Weekly") || h.listTitle() != q {
		t.Fatalf("%s: %q", h.listTitle(), h.tt.Texts())
	}
	h.renaming.name.Set("通知")
	h.renaming.query.Set(q)
	h.settle()
	h.shot(t, "rename-search")
	h.tt.Click("保存")
	h.settle()
	if h.settings.Searches[0].Name != "通知" || h.listTitle() != "通知" {
		t.Fatalf("searches %+v, title %s", h.settings.Searches, h.listTitle())
	}
	h.dropSearch(q)
	h.settle()
	if len(h.settings.Searches) != 0 || h.tt.HasText("已保存的搜索") || h.list.source().query != "" {
		t.Errorf("searches %+v: %q", h.settings.Searches, h.tt.Texts())
	}
}

func TestSearchSyntaxMenu(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("搜索语法")
	h.tt.Frame()
	if menu := h.tt.Menu(); !slices.Contains(menu, "发件人") || !slices.Contains(menu, "任一个词") {
		t.Fatalf("menu %q", menu)
	}
	if err := h.tt.ChooseMenuItem("发件人"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.typed.Peek() != "from:" || !h.searchField.FocusWithin() {
		t.Errorf("typed %q", h.typed.Peek())
	}
}
