package app

import (
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
)

func TestUnifiedInbox(t *testing.T) {
	h := newHarness(t, false)
	if h.tt.HasText("所有账户") {
		t.Fatal("one account shows every account's mailboxes")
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
	// The first 收件箱 is every account's, above each account's own.
	if err := h.tt.Click("收件箱"); err != nil {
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
	h.tt.Click("收件箱")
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

// TestAllAccounts lists every account's mailboxes of a role as one.
func TestAllAccounts(t *testing.T) {
	h := newHarness(t, false)
	h.accounts.List = append(h.accounts.List, config.Account{ID: "b", Kind: config.KindGmail, Email: "kaede@work.example", Username: "kaede", Color: config.Colors[1]})
	h.shownAccounts.Notify()
	boxes, err := h.store.SetMailboxes("b", []store.Mailbox{{Name: "INBOX", Role: store.RoleInbox}, {Name: "[Gmail]/All Mail", Role: store.RoleAll},
		{Name: "[Gmail]/Drafts", Role: store.RoleDrafts}, {Name: "[Gmail]/Sent Mail", Role: store.RoleSent}})
	if err != nil {
		t.Fatal(err)
	}
	id := map[string]int64{}
	for _, b := range boxes {
		id[b.Name] = b.ID
	}
	me := store.Address{Name: "Kaede", Addr: "kaede@work.example"}
	mio := store.Address{Name: "Mio", Addr: "mio@work.example"}
	now := time.Now()
	if err := h.store.AddMessages([]store.Message{
		{Account: "b", Mailbox: id["[Gmail]/Sent Mail"], UID: 1, MessageID: "bs1", Subject: "Offer letter", From: me,
			Recipients: store.Recipients{To: []store.Address{mio}}, Date: now.Add(-2 * time.Hour), Flags: store.Seen},
		{Account: "b", Mailbox: id["[Gmail]/Drafts"], UID: 1, MessageID: "bd1", Subject: "Draft plan", From: me,
			Recipients: store.Recipients{To: []store.Address{mio}}, Date: now.Add(-time.Hour), Flags: store.Seen | store.Draft},
		{Account: "b", Mailbox: id["INBOX"], UID: 1, MessageID: "bi1", Subject: "Lunch on Friday", From: mio,
			Date: now.Add(-3 * time.Hour), Flags: store.Seen | store.Flagged},
	}); err != nil {
		t.Fatal(err)
	}
	h.reload()
	h.settle()
	if !h.tt.HasText("所有账户") {
		t.Fatalf("no section of every account: %q", h.tt.Texts())
	}
	// Archive is a's Archive and b's All Mail; no account has Snoozed.
	want := []string{store.RoleInbox, store.RoleFlagged, store.RoleDrafts, store.RoleSent, store.RoleArchive, store.RoleJunk, store.RoleTrash}
	if got := ui.Untrack(h.unifiedShown); !slices.Equal(got, want) {
		t.Errorf("lists %q, want %q", got, want)
	}
	h.shot(t, "all-accounts")

	if err := h.tt.Click("已发送"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.nav.Peek() != navAll+store.RoleSent {
		t.Fatalf("chose %q", h.nav.Peek())
	}
	if !h.tt.HasText("Offer letter") || !h.tt.HasText("本周周报") {
		t.Fatalf("not every account's sent mail: %q", h.tt.Texts())
	}
	// Sent says whom the mail went to.
	if !h.tt.HasText("Mio") {
		t.Errorf("no recipient: %q", h.tt.Texts())
	}
	h.shot(t, "all-accounts-sent")

	h.tt.Click("已加星标")
	h.settle()
	if !h.tt.HasText("Lunch on Friday") || !h.tt.HasText("Your November invoice") {
		t.Fatalf("not every account's starred mail: %q", h.tt.Texts())
	}
	// Starred mail is acted on where it is.
	h.tt.Click("Lunch on Friday")
	h.settle()
	if account, _ := h.scopeOf(h.list.opened.Peek()); account != "b" {
		t.Errorf("the thread opened in %q", account)
	}

	// G then D goes to Drafts, every account's while theirs show.
	h.tt.Key(0, ui.KeyG)
	h.tt.Key(0, ui.KeyD)
	h.settle()
	if h.nav.Peek() != navAll+store.RoleDrafts || !h.tt.HasText("Draft plan") {
		t.Fatalf("G D chose %q: %q", h.nav.Peek(), h.tt.Texts())
	}
}

func TestUnifiedBox(t *testing.T) {
	gmail := []store.Mailbox{{ID: 1, Role: store.RoleAll}, {ID: 2, Role: store.RoleInbox}, {ID: 3, Name: snoozeName}}
	if b, ok := unifiedBox(gmail, store.RoleArchive); !ok || b.ID != 1 {
		t.Errorf("Gmail's archive %d %v", b.ID, ok)
	}
	if b, ok := unifiedBox(gmail, roleSnoozed); !ok || b.ID != 3 {
		t.Errorf("Snoozed %d %v", b.ID, ok)
	}
	imap := []store.Mailbox{{ID: 4, Role: store.RoleArchive}, {ID: 5, Role: store.RoleAll}, {ID: 6, Role: store.RoleJunk, NoSelect: true}}
	if b, _ := unifiedBox(imap, store.RoleArchive); b.ID != 4 {
		t.Errorf("archive %d", b.ID)
	}
	if _, ok := unifiedBox(imap, store.RoleJunk); ok {
		t.Error("a mailbox that holds no mail is listed")
	}
}

func TestBoxBadge(t *testing.T) {
	for _, c := range []struct {
		box  store.Mailbox
		want int
	}{
		{store.Mailbox{Role: store.RoleInbox, Unread: 3, Threads: 9}, 3},
		{store.Mailbox{Role: store.RoleDrafts, Threads: 2}, 2},
		{store.Mailbox{Role: store.RoleSent, Unread: 1, Threads: 5}, 0},
		{store.Mailbox{Role: store.RoleJunk, Unread: 7, Threads: 7}, 0},
		{store.Mailbox{Name: "Projects", Unread: 4, Threads: 6}, 4},
	} {
		if got := boxBadge(c.box); got != c.want {
			t.Errorf("%+v: %d, want %d", c.box, got, c.want)
		}
	}
}
