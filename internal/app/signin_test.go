package app

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/oauth"
	"github.com/Bush2021/fumi/internal/store"
)

func TestGmailAccount(t *testing.T) {
	h := newHarness(t, false)
	h.accounts.List = append(h.accounts.List, config.Account{ID: "g", Kind: config.KindGmail, Email: "me@gmail.com", Color: config.Colors[1]})
	boxes, err := h.store.SetMailboxes("g", []store.Mailbox{{Name: "INBOX", Role: store.RoleInbox, Remote: "INBOX"},
		{Name: "[Gmail]/All Mail", Role: store.RoleAll}, {Name: "TRASH", Role: store.RoleTrash, Remote: "TRASH"}})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, b := range boxes {
		ids[b.Role] = b.ID
	}
	h.store.AddMessages([]store.Message{
		{Account: "g", Mailbox: ids[store.RoleInbox], Remote: "m1", MessageID: "m1@x", Subject: "Hello", From: store.Address{Name: "Ada", Addr: "ada@example.com"}, Date: time.Now()},
		{Account: "g", Mailbox: ids[store.RoleAll], Remote: "m1", MessageID: "m1@x", Subject: "Hello", From: store.Address{Name: "Ada", Addr: "ada@example.com"}, Date: time.Now()},
	})
	h.settings.Categories["ada@example.com"] = "important"
	h.settle()
	if b, ok := h.archiveBox("g"); !ok || b.ID != ids[store.RoleAll] {
		t.Fatalf("archive goes to %+v", b)
	}
	h.choose("m" + strconv.FormatInt(ids[store.RoleInbox], 10))
	h.settle()
	h.tt.Click("Ada")
	h.settle()
	h.tt.Key(0, ui.KeyE)
	h.settle()
	due, _ := h.store.DueOps("g", time.Now().Add(undoWindow))
	moves := 0
	for _, op := range due {
		if op.Kind == store.OpMove {
			moves++
			if op.Dest != ids[store.RoleAll] {
				t.Errorf("archived to %d", op.Dest)
			}
		}
	}
	if moves != 1 {
		t.Errorf("ops %+v", due)
	}
	if h.canIn(verbDelete, "g", ids[store.RoleTrash]) {
		t.Error("a delete for good in Gmail's trash")
	}

	// A sign-in gone: Settings offers to sign in again.
	h.engines["g"] = &running{status: ui.NewSignal(backend.Status{State: backend.Failed, Err: errors.Join(backend.ErrAuth, oauth.ErrRevoked)})}
	h.nav.Set(navSettings)
	h.settle()
	if !h.tt.HasText("重新登录") || !h.tt.HasText("登录已经失效，在设置里重新登录。") {
		t.Errorf("%q", h.tt.Texts())
	}
	h.shot(t, "settings-gmail")
	h.form.start()
	h.settle()
	if !h.tt.HasText("Gmail") || !h.tt.HasText("Outlook / Microsoft 365") || !h.tt.HasText("其他邮箱") {
		t.Errorf("%q", h.tt.Texts())
	}
	// Without a Google client, Gmail takes an app password, and the
	// client's fields wait under a fold.
	h.tt.Click("Gmail")
	h.settle()
	if !h.tt.HasText("应用专用密码") || !h.tt.HasText("用浏览器登录") || !h.tt.HasText("创建应用专用密码") {
		t.Errorf("Gmail shows %q", h.tt.Texts())
	}
	h.shot(t, "add-account-gmail")
	h.form.browser.Set(true)
	h.settle()
	h.shot(t, "add-account-gmail-browser")
	// Going back keeps the address typed.
	h.form.email.Set("me@gmail.com")
	h.form.pick.Set("")
	h.settle()
	h.tt.Click("Outlook / Microsoft 365")
	h.settle()
	if !h.tt.HasText("打开 Microsoft Entra") || h.form.busy.Peek() || h.form.email.Peek() != "me@gmail.com" {
		t.Errorf("Microsoft shows %q", h.tt.Texts())
	}
	h.shot(t, "add-account-oauth")

	// With a client ID in Settings, its button signs in.
	h.form.open.Set(false)
	h.settle()
	if !h.tt.HasText("Google 客户端 ID") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.settings.MicrosoftClientID = " app-id "
	if p := h.provider(config.KindGraph); !p.Configured() || p.Config.ClientID != "app-id" {
		t.Errorf("provider %+v", p.Config)
	}
	if h.provider(config.KindGmail).Configured() {
		t.Error("Google configured without an ID")
	}
	h.shot(t, "settings-clients")
}
