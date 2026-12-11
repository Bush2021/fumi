package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Dropping old bodies and compacting gives their room back to the disk,
// the log included.
func TestDropBodiesCompact(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}})
	day := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	if err := s.AddMessages([]Message{{Account: "a", Mailbox: boxes[0].ID, UID: 1, MessageID: "1", Date: day, Subject: "Old"}}); err != nil {
		t.Fatal(err)
	}
	threads, _ := s.Threads(boxes[0].ID)
	msgs, _ := s.ThreadMessages(threads[0], boxes[0].ID)
	id := msgs[0].ID
	if err := s.SaveBody("a", id, Body{Text: strings.Repeat("old notes ", 300_000)}, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	kept, err := s.BodiesBefore(day.Add(time.Hour))
	if err != nil || len(kept) != 1 || kept[0].Bytes < 3_000_000 {
		t.Fatalf("kept %+v, %v", kept, err)
	}
	size := func() int64 {
		var n int64
		for _, f := range []string{"mail.db", "mail.db-wal"} {
			if fi, err := os.Stat(filepath.Join(dir, f)); err == nil {
				n += fi.Size()
			}
		}
		return n
	}
	full := size()
	if err := s.DropBodies([]int64{id}); err != nil {
		t.Fatal(err)
	}
	if err := s.Compact(); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Body(id); ok {
		t.Error("the body stayed")
	}
	if n := size(); n > full/4 {
		t.Errorf("the cache takes %d bytes, %d before", n, full)
	}
}
