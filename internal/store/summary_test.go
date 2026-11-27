package store

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"
)

// summary returns the rows of mailbox_threads, and those the messages give
// when grouped afresh.
func summary(t *testing.T, s *Store) (kept, want []string) {
	t.Helper()
	row := func(out *[]string) func(*sqlite3.Stmt) {
		return func(st *sqlite3.Stmt) {
			*out = append(*out, fmt.Sprintf("%d/%d %d %s %d unread %d", st.ColumnInt64(0), st.ColumnInt64(1), st.ColumnInt64(2),
				st.ColumnText(3), st.ColumnInt64(4), st.ColumnInt64(5)))
		}
	}
	if err := s.r.query("SELECT mailbox, thread, date, from_addr, kind, unread FROM mailbox_threads ORDER BY mailbox, thread", nil, row(&kept)); err != nil {
		t.Fatal(err)
	}
	// SQLite takes the bare columns of the row max() chose.
	err := s.r.query("SELECT m.mailbox, m.thread, max(m.date), m.from_addr, m.kind, sum(m.flags & 1 = 0) FROM messages m WHERE "+visible+
		" GROUP BY m.mailbox, m.thread ORDER BY m.mailbox, m.thread", nil, row(&want))
	if err != nil {
		t.Fatal(err)
	}
	return kept, want
}

func checkSummary(t *testing.T, s *Store, step string) {
	t.Helper()
	if kept, want := summary(t, s); !slices.Equal(kept, want) {
		t.Errorf("%s: mailbox_threads\n%q\nwant\n%q", step, kept, want)
	}
}

// TestThreadSummary follows mailbox_threads through what changes the
// threads of a mailbox: new mail joining threads, flags, a move on its
// way, its undo, an expunge of the latest message and a reset.
func TestThreadSummary(t *testing.T) {
	s := open(t)
	boxes, err := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}, {Name: "Archive", Role: RoleArchive}})
	if err != nil {
		t.Fatal(err)
	}
	inbox, archive := boxes[0].ID, boxes[1].ID
	if boxes[0].Role != RoleInbox {
		inbox, archive = archive, inbox
	}
	at := func(h int) time.Time { return time.Date(2026, 11, 20, h, 0, 0, 0, time.UTC) }
	msg := func(box int64, uid uint32, id string, h int, from string, flags Flags, refs ...string) Message {
		return Message{Account: "a", Mailbox: box, UID: uid, MessageID: id, Date: at(h), Subject: id, From: Address{Addr: from}, Flags: flags, References: refs}
	}
	err = s.AddMessages([]Message{
		msg(inbox, 1, "a@x", 1, "ada@x", 0),
		msg(inbox, 2, "b@x", 2, "bo@x", Seen),
		msg(archive, 1, "d@x", 3, "di@x", 0, "a@x"),
		msg(inbox, 3, "e@x", 9, "eve@x", Deleted),
	})
	if err != nil {
		t.Fatal(err)
	}
	checkSummary(t, s, "added")
	// c joins the threads of a and b into one.
	if err := s.AddMessages([]Message{msg(inbox, 4, "c@x", 4, "cy@x", 0, "a@x", "b@x")}); err != nil {
		t.Fatal(err)
	}
	checkSummary(t, s, "joined")
	if kept, _ := summary(t, s); len(kept) != 2 {
		t.Errorf("rows %q, want one a mailbox", kept)
	}
	if err := s.SetFlags("a", inbox, map[uint32]Flags{4: Seen, 1: Seen}); err != nil {
		t.Fatal(err)
	}
	checkSummary(t, s, "read")
	ids, _ := s.IDsOf(inbox, []uint32{4})
	moved, err := s.Enqueue("a", []Op{{Message: ids[0], Kind: OpMove, Dest: archive, Due: time.Now().Add(time.Hour)}})
	if err != nil {
		t.Fatal(err)
	}
	checkSummary(t, s, "moving")
	if _, err := s.Undo("a", moved); err != nil {
		t.Fatal(err)
	}
	checkSummary(t, s, "undone")
	if err := s.RemoveUIDs("a", inbox, []uint32{4}); err != nil {
		t.Fatal(err)
	}
	checkSummary(t, s, "latest expunged")
	if err := s.ResetMailbox("a", inbox); err != nil {
		t.Fatal(err)
	}
	checkSummary(t, s, "reset")
}
