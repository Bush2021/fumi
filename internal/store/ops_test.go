package store

import (
	"strings"
	"testing"
	"time"
)

func TestContacts(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}, {Name: "Sent", Role: RoleSent}})
	inbox, sent := boxes[0].ID, boxes[1].ID
	if boxes[0].Role != RoleInbox {
		inbox, sent = sent, inbox
	}
	s.AddMessages([]Message{
		{Account: "a", Mailbox: inbox, UID: 1, MessageID: "1", From: Address{"Lin Xiao", "lin@x.com"}},
		{Account: "a", Mailbox: inbox, UID: 2, MessageID: "2", From: Address{"Lina", "lina@x.com"}},
		{Account: "a", Mailbox: inbox, UID: 3, MessageID: "3", From: Address{"Lina", "lina@x.com"}},
		{Account: "a", Mailbox: inbox, UID: 4, MessageID: "4", From: Address{"", "noreply@lin.com"}},
		{Account: "a", Mailbox: sent, UID: 1, MessageID: "5", From: Address{"Me", "me@x.com"},
			Recipients: Recipients{To: []Address{{"林晓", "lin@x.com"}}}},
	})
	got, err := s.Contacts("a", "lin", 5, "me@x.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Addr != "lin@x.com" || got[0].Name != "林晓" || got[1].Addr != "lina@x.com" {
		t.Errorf("contacts %+v", got)
	}
	if got, _ := s.Contacts("a", "林", 5); len(got) != 1 {
		t.Errorf("by name %+v", got)
	}
	if got, _ := s.Contacts("a", "me", 5, "me@x.com"); len(got) != 0 {
		t.Errorf("own %+v", got)
	}
}

func TestSearchContacts(t *testing.T) {
	s := open(t)
	for _, acc := range []string{"a", "b"} {
		boxes, err := s.SetMailboxes(acc, []Mailbox{{Name: "INBOX", Role: RoleInbox}, {Name: "Junk", Role: RoleJunk}})
		if err != nil {
			t.Fatal(err)
		}
		inbox, junk := boxes[0].ID, boxes[1].ID
		if boxes[0].Role != RoleInbox {
			inbox, junk = junk, inbox
		}
		if err := s.AddMessages([]Message{
			{Account: acc, Mailbox: inbox, UID: 1, MessageID: "1" + acc, From: Address{"Lin", "lin@" + acc + ".com"}},
			{Account: acc, Mailbox: inbox, UID: 2, MessageID: "2" + acc, From: Address{"Lin Bank", "noreply@" + acc + ".com"}},
			{Account: acc, Mailbox: junk, UID: 1, MessageID: "3" + acc, From: Address{"Lin Spam", "spam@" + acc + ".com"}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	for account, want := range map[string]string{"a": "lin@a.com noreply@a.com", "": "lin@a.com lin@b.com noreply@a.com noreply@b.com"} {
		got, err := s.SearchContacts(account, "lin", 9)
		if err != nil {
			t.Fatal(err)
		}
		var addrs []string
		for _, c := range got {
			addrs = append(addrs, c.Addr)
		}
		if g := strings.Join(addrs, " "); g != want {
			t.Errorf("account %q: %s, want %s", account, g, want)
		}
	}
}

func TestOps(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}, {Name: "Archive", Role: RoleArchive}})
	inbox, archive := boxes[1].ID, boxes[0].ID
	if boxes[0].Role == RoleInbox {
		inbox, archive = archive, inbox
	}
	if err := s.AddMessages([]Message{
		{Account: "a", Mailbox: inbox, UID: 1, MessageID: "1", Subject: "One"},
		{Account: "a", Mailbox: inbox, UID: 2, MessageID: "2", Subject: "Two"},
	}); err != nil {
		t.Fatal(err)
	}
	threads, _ := s.Threads(inbox)
	targets, _ := s.Targets("a", inbox, threads)
	if len(targets) != 2 {
		t.Fatalf("targets %+v", targets)
	}
	one, two := targets[0], targets[1]
	now := time.Now()
	if _, err := s.Enqueue("a", []Op{{Message: one.ID, Kind: OpFlag, Flag: Seen, Set: true, Due: now}}); err != nil {
		t.Fatal(err)
	}
	// A sync that read the flags before the op was made leaves it be, and
	// takes the server's others.
	if err := s.SetFlags("a", inbox, map[uint32]Flags{1: Flagged}); err != nil {
		t.Fatal(err)
	}
	if m, _, _ := s.Message(one.ID); m.Flags != Seen|Flagged {
		t.Errorf("flags %b", m.Flags)
	}
	moved, err := s.Enqueue("a", []Op{{Message: two.ID, Kind: OpMove, Dest: archive, Due: now.Add(time.Hour)}})
	if err != nil {
		t.Fatal(err)
	}
	if threads, _ := s.Threads(inbox); len(threads) != 1 {
		t.Errorf("a message moved still shows: %v", threads)
	}
	due, _ := s.DueOps("a", now)
	if len(due) != 1 || due[0].UID != 1 || due[0].Mailbox != inbox {
		t.Fatalf("due %+v", due)
	}
	if next, ok := s.NextOp("a"); !ok || !next.Equal(now.Truncate(time.Millisecond)) {
		t.Errorf("next %v %v", next, ok)
	}
	if n, err := s.Undo("a", moved); err != nil || n != 1 {
		t.Fatalf("undo %d %v", n, err)
	}
	if threads, _ := s.Threads(inbox); len(threads) != 2 {
		t.Errorf("a move taken back does not show: %v", threads)
	}
	if err := s.FinishOps("a", due, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.NextOp("a"); ok {
		t.Error("ops left")
	}

	// A move refused shows the message again; one made takes it out.
	ids, _ := s.Enqueue("a", []Op{{Message: two.ID, Kind: OpMove, Dest: archive, Due: now}})
	due, _ = s.DueOps("a", now)
	if len(ids) != 1 || len(due) != 1 {
		t.Fatalf("due %+v", due)
	}
	s.FinishOps("a", due, false)
	if uids, _ := s.UIDs(inbox); len(uids) != 2 {
		t.Errorf("uids %v", uids)
	}
	if threads, _ := s.Threads(inbox); len(threads) != 2 {
		t.Errorf("a move refused does not show: %v", threads)
	}
	s.Enqueue("a", []Op{{Message: two.ID, Kind: OpMove, Dest: archive, Due: now}})
	due, _ = s.DueOps("a", now)
	s.FinishOps("a", due, true)
	if uids, _ := s.UIDs(inbox); len(uids) != 1 {
		t.Errorf("uids %v", uids)
	}
}

func TestOpReplacedWhileMade(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}})
	inbox := boxes[0].ID
	if err := s.AddMessages([]Message{{Account: "a", Mailbox: inbox, UID: 1, MessageID: "1"}}); err != nil {
		t.Fatal(err)
	}
	threads, _ := s.Threads(inbox)
	targets, _ := s.Targets("a", inbox, threads)
	now := time.Now()
	s.Enqueue("a", []Op{{Message: targets[0].ID, Kind: OpFlag, Flag: Seen, Set: true, Due: now}})
	making, _ := s.DueOps("a", now)
	// Marked unread again while the engine marks it read: finishing the
	// first must leave the second.
	s.Enqueue("a", []Op{{Message: targets[0].ID, Kind: OpFlag, Flag: Seen, Set: false, Due: now}})
	if err := s.FinishOps("a", making, true); err != nil {
		t.Fatal(err)
	}
	if left, _ := s.DueOps("a", now); len(left) != 1 || left[0].Set {
		t.Errorf("ops left %+v", left)
	}
}

// A flag the server refused goes back as the server keeps it, unless the
// user changed it again while the op was made.
func TestRefusedFlag(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}})
	s.AddMessages([]Message{{Account: "a", Mailbox: boxes[0].ID, UID: 1, MessageID: "1"}})
	threads, _ := s.Threads(boxes[0].ID)
	targets, _ := s.Targets("a", boxes[0].ID, threads)
	id, now := targets[0].ID, time.Now()
	s.Enqueue("a", []Op{{Message: id, Kind: OpFlag, Flag: Flagged, Set: true, Due: now}})
	due, _ := s.DueOps("a", now)
	if err := s.FinishOps("a", due, false); err != nil {
		t.Fatal(err)
	}
	if m, _, _ := s.Message(id); m.Flags&Flagged != 0 {
		t.Errorf("a refused star stayed: %b", m.Flags)
	}

	s.Enqueue("a", []Op{{Message: id, Kind: OpFlag, Flag: Flagged, Set: true, Due: now}})
	due, _ = s.DueOps("a", now)
	// Starred again while the first op was made.
	s.Enqueue("a", []Op{{Message: id, Kind: OpFlag, Flag: Flagged, Set: true, Due: now}})
	s.FinishOps("a", due, false)
	if m, _, _ := s.Message(id); m.Flags&Flagged == 0 {
		t.Errorf("the user's later star went: %b", m.Flags)
	}
}
