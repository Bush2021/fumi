package store

import (
	"testing"
	"time"
)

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
