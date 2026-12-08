package app

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
)

func TestUnifiedInbox(t *testing.T) {
	h := newHarness(t, false)
	if h.tt.HasText("所有收件箱") {
		t.Fatal("one account shows the unified inbox")
	}
	h.accounts.List = append(h.accounts.List, config.Account{ID: "b", Email: "kaede@work.example", Username: "kaede", Color: config.Colors[1]})
	h.shownAccounts.Notify()
	boxes, err := h.store.SetMailboxes("b", []store.Mailbox{{Name: "INBOX", Role: store.RoleInbox}, {Name: "Archive", Role: store.RoleArchive}})
	if err != nil {
		t.Fatal(err)
	}
	// SetMailboxes returns them by name.
	archiveB, inboxB := boxes[0].ID, boxes[1].ID
	if err := h.store.AddMessages([]store.Message{{Account: "b", Mailbox: inboxB, UID: 1, MessageID: "b1", Subject: "Design review",
		From: store.Address{Name: "Mio", Addr: "mio@work.example"}, Date: time.Now().Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	h.settings.Categories["mio@work.example"] = "important"
	h.settle()
	if err := h.tt.Click("所有收件箱"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tt.HasText("Mio") || !h.tt.HasText("林晓, 我") || !h.tt.HasText("GitHub") {
		t.Fatalf("unified %q", h.tt.Texts())
	}
	h.shot(t, "unified")
	h.nav.Set(navSettings)
	h.settle()
	if _, ok := h.tt.Find("账户颜色"); !ok {
		t.Errorf("no color in settings: %q", h.tt.Texts())
	}
	h.shot(t, "settings-colors")
	h.setAccountColor("b", s.Hex("#10b981"))
	if acc, _ := h.account("b"); acc.Color != "#10b981" {
		t.Errorf("color %q", acc.Color)
	}
	h.tt.Click("所有收件箱")
	h.settle()
	// Mio's thread is of b; GitHub's of a.
	h.tt.Click("Mio")
	h.settle()
	if !h.tt.HasText("mio@work.example") {
		t.Fatalf("not opened: %q", h.tt.Texts())
	}
	h.clickWith(ui.Cmd, "GitHub")
	h.settle()
	h.tt.Key(0, ui.KeyE)
	h.settle()
	if h.tt.HasText("Mio") || h.tt.HasText("GitHub") || !h.tt.HasText("已归档 2 个会话") {
		t.Fatalf("%q", h.tt.Texts())
	}
	for account, archive := range map[string]int64{"a": h.box("Archive").ID, "b": archiveB} {
		due, _ := h.store.DueOps(account, time.Now().Add(undoWindow))
		if len(due) == 0 {
			t.Errorf("%s: no ops", account)
		}
		for _, op := range due {
			if op.Kind == store.OpMove && op.Dest != archive {
				t.Errorf("%s: moved to %d, not its archive %d", account, op.Dest, archive)
			}
		}
	}
	h.tt.Key(0, ui.KeyZ)
	h.settle()
	if !h.tt.HasText("Mio") || !h.tt.HasText("GitHub") {
		t.Errorf("undo did not bring both back: %q", h.tt.Texts())
	}
}
