package store

import (
	"testing"
	"time"
)

func TestKindOf(t *testing.T) {
	for _, c := range []struct {
		from, unsub, listID, prec, auto string
		want                            Kind
	}{
		{"ada@x", "", "", "", "", KindPerson},
		{"notifications@github.com", "<mailto:u@x>", "repo <repo.github.com>", "list", "", KindAutomated},
		{"news@shop.com", "<https://u>", "", "", "", KindBulk},
		{"dev@lists.x", "", "<dev.lists.x>", "", "", KindBulk},
		{"noreply@bank.com", "", "", "", "", KindAutomated},
		{"noreply@shop.com", "<https://u>", "", "bulk", "", KindBulk},
		{"ada@x", "", "", "", "auto-replied", KindAutomated},
		{"ada@x", "", "", "", "no", KindPerson},
	} {
		if got := KindOf(c.from, c.unsub, c.listID, c.prec, c.auto); got != c.want {
			t.Errorf("%s: %v, want %v", c.from, got, c.want)
		}
	}
}

func TestInboxThreads(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}, {Name: "Sent", Role: RoleSent}})
	inbox, sent := boxes[0].ID, boxes[1].ID
	day := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	if err := s.AddMessages([]Message{
		{Account: "a", Mailbox: sent, UID: 1, MessageID: "s1", Date: day, From: Address{"Me", "me@x"},
			Recipients: Recipients{To: []Address{{"Bo", "Bo@X"}}}, Flags: Seen},
		{Account: "a", Mailbox: inbox, UID: 1, MessageID: "1", Date: day.Add(1 * time.Hour), From: Address{"Bo", "bo@x"}, Flags: Seen},
		{Account: "a", Mailbox: inbox, UID: 2, MessageID: "2", Date: day.Add(2 * time.Hour), From: Address{"", "cy@x"}},
		{Account: "a", Mailbox: inbox, UID: 3, MessageID: "3", Date: day.Add(3 * time.Hour), From: Address{"", "news@y"}, Kind: KindBulk, Flags: Seen},
		{Account: "a", Mailbox: inbox, UID: 4, MessageID: "4", Date: day.Add(4 * time.Hour), From: Address{"", "alerts@z"}, Kind: KindAutomated},
		// Cy wrote first; the account answered in the thread.
		{Account: "a", Mailbox: inbox, UID: 5, MessageID: "5", Date: day.Add(5 * time.Hour), From: Address{"", "dee@x"}},
		{Account: "a", Mailbox: sent, UID: 2, MessageID: "s2", InReplyTo: "5", Date: day.Add(6 * time.Hour), From: Address{"Me", "me@x"},
			Recipients: Recipients{To: []Address{{"", "dee2@x"}}}, Flags: Seen},
	}); err != nil {
		t.Fatal(err)
	}
	unread, err := s.InboxThreads("a", inbox, true)
	if err != nil || len(unread) != 3 {
		t.Fatalf("unread %+v %v", unread, err)
	}
	arrived, err := s.Arrivals(1, 10)
	if err != nil || len(arrived) != 3 || arrived[0].From != "dee@x" || arrived[0].Category() != Important || arrived[2].Category() != Important {
		t.Fatalf("arrivals %+v %v", arrived, err)
	}
	if last, _ := s.LastMessage(); last != arrived[0].ID+1 {
		t.Errorf("last %d, after %d", last, arrived[0].ID)
	}
	got, err := s.InboxThreads("a", inbox, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		from   string
		cat    Category
		unread bool
	}{{"dee@x", Important, true}, {"alerts@z", Notifications, true}, {"news@y", Newsletters, false}, {"cy@x", Important, true}, {"bo@x", Important, false}}
	if len(got) != len(want) {
		t.Fatalf("threads %+v", got)
	}
	for i, w := range want {
		if g := got[i]; g.From != w.from || g.Category() != w.cat || g.Unread != w.unread {
			t.Errorf("%d: %+v (%v), want %+v", i, g, g.Category(), w)
		}
	}
}
