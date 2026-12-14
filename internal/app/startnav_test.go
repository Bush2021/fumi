package app

import (
	"strconv"
	"testing"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
)

func TestStartNav(t *testing.T) {
	h := newHarness(t, false)
	h.settle()
	inboxA := "m" + strconv.FormatInt(h.box("INBOX").ID, 10)
	if got := h.nav.Peek(); got != inboxA {
		t.Fatalf("one account starts at %q, not its inbox %q", got, inboxA)
	}
	if h.settings.Last != inboxA {
		t.Errorf("last %q", h.settings.Last)
	}
	h.accounts.List = append(h.accounts.List, config.Account{ID: "b", Email: "aki@work.example", Username: "aki", Color: config.Colors[1]})
	h.shownAccounts.Notify()
	boxes, err := h.store.SetMailboxes("b", []store.Mailbox{{Name: "INBOX", Role: store.RoleInbox}, {Name: "Archive", Role: store.RoleArchive}})
	if err != nil {
		t.Fatal(err)
	}
	archiveB := "m" + strconv.FormatInt(boxes[0].ID, 10)
	start := func(last string) string {
		h.settings.Last = last
		h.nav.Set("")
		h.reload()
		h.settle()
		return h.nav.Peek()
	}
	for _, c := range []struct{ last, want string }{
		{"", navUnified},
		{"m999999", navUnified},
		{archiveB, archiveB},
		{navAll + store.RoleSent, navAll + store.RoleSent},
		{navAll + "nothing", navUnified},
	} {
		if got := start(c.last); got != c.want {
			t.Errorf("last %q: starts at %q, want %q", c.last, got, c.want)
		}
	}
	h.choose(archiveB)
	if h.settings.Last != archiveB {
		t.Errorf("choosing kept %q", h.settings.Last)
	}
	h.accounts.List = h.accounts.List[:1]
	h.shownAccounts.Notify()
	if got := start(navUnified); got != inboxA {
		t.Errorf("one account left: starts at %q", got)
	}
}
