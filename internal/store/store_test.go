package store

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/ext/fts5"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestThreadsJoinByReferences(t *testing.T) {
	s := open(t)
	boxes, err := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}, {Name: "Sent", Role: RoleSent}})
	if err != nil {
		t.Fatal(err)
	}
	inbox, sent := boxes[0].ID, boxes[1].ID
	day := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	// The reply arrives before what it answers: they join when it comes.
	msgs := []Message{
		{Account: "a", Mailbox: inbox, UID: 2, MessageID: "c@x", References: []string{"a@x", "b@x"}, Date: day.Add(2 * time.Hour), Subject: "Re: 周报", From: Address{"Bo", "bo@x"}},
		{Account: "a", Mailbox: inbox, UID: 3, MessageID: "z@x", Date: day.Add(3 * time.Hour), Subject: "Other", From: Address{"Cy", "cy@x"}, Flags: Seen},
	}
	if err := s.AddMessages(msgs); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMessages([]Message{
		{Account: "a", Mailbox: inbox, UID: 1, MessageID: "a@x", Date: day, Subject: "周报", From: Address{"Ada", "ada@x"}, Flags: Seen},
		{Account: "a", Mailbox: sent, UID: 1, MessageID: "b@x", InReplyTo: "a@x", Date: day.Add(time.Hour), Subject: "Re: 周报", From: Address{"Me", "me@x"}, Flags: Seen},
	}); err != nil {
		t.Fatal(err)
	}
	threads, err := s.Threads(inbox)
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 2 {
		t.Fatalf("threads %v", threads)
	}
	rows, err := s.ThreadRows("a", inbox, threads)
	if err != nil {
		t.Fatal(err)
	}
	r := rows[threads[1]]
	if r.Count != 3 || !r.Unread || r.Subject != "周报" || !slices.Equal(r.Senders, []string{"Ada", "", "Bo"}) {
		t.Errorf("row %+v", r)
	}
	if rows[threads[0]].Unread {
		t.Error("a read thread shows unread")
	}
	got, err := s.ThreadMessages(threads[1], inbox)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].MessageID != "a@x" || got[2].MessageID != "c@x" {
		t.Errorf("messages %v", got)
	}
}

func TestSearch(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}})
	inbox := boxes[0].ID
	if err := s.AddMessages([]Message{
		{Account: "a", Mailbox: inbox, UID: 1, MessageID: "1", Subject: "本周周报内容", From: Address{"Ada Lovelace", "ada@x"}},
		{Account: "a", Mailbox: inbox, UID: 2, MessageID: "2", Subject: "Quarterly report", From: Address{"Bo", "bo@x"}, Flags: Seen},
	}); err != nil {
		t.Fatal(err)
	}
	msgs, _ := s.WithoutBodies(inbox, time.Time{}, 10)
	for _, m := range msgs {
		if m.UID == 2 {
			if err := s.SaveBody("a", m.ID, Body{Text: "numbers"}, nil, "numbers", "the 销售额 numbers"); err != nil {
				t.Fatal(err)
			}
		}
	}
	for q, want := range map[string]int{
		"周报": 1, "周": 1, "周报内": 1, "报告": 0, "quart": 1, "from:ada": 1, "销售": 1, "numbers": 1,
		"is:unread": 1, "subject:report": 1, "lovelace 周报": 1, "lovelace report": 0,
	} {
		got, err := s.Search("a", ParseQuery(q), 10)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if len(got) != want {
			t.Errorf("%q found %d threads, want %d (%+v)", q, len(got), want, ParseQuery(q).Expr)
		}
	}
}

func TestRemoveAndFlags(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}})
	inbox := boxes[0].ID
	s.AddMessages([]Message{{Account: "a", Mailbox: inbox, UID: 5, MessageID: "m", Subject: "x"}})
	if err := s.SetFlags("a", inbox, map[uint32]Flags{5: Seen | Flagged}); err != nil {
		t.Fatal(err)
	}
	boxes, _ = s.Mailboxes("a")
	if boxes[0].Unread != 0 {
		t.Errorf("unread %d", boxes[0].Unread)
	}
	if err := s.RemoveUIDs("a", inbox, []uint32{5}); err != nil {
		t.Fatal(err)
	}
	if uids, _ := s.UIDs(inbox); len(uids) != 0 {
		t.Errorf("uids %v", uids)
	}
	if got, _ := s.Search("a", ParseQuery("x"), 10); len(got) != 0 {
		t.Errorf("a removed message is found: %v", got)
	}
}

func TestSearchFields(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}, {Name: "Trash", Role: RoleTrash}})
	inbox, trash := boxes[0].ID, boxes[1].ID
	if boxes[0].Role != RoleInbox {
		inbox, trash = trash, inbox
	}
	if err := s.AddMessages([]Message{
		{Account: "a", Mailbox: inbox, UID: 1, MessageID: "1", Subject: "Plan", From: Address{"Ada", "ada@x"},
			Recipients: Recipients{To: []Address{{"Bo", "bo@x"}}, Cc: []Address{{"Cy", "cy@x"}}}},
		{Account: "a", Mailbox: trash, UID: 1, MessageID: "2", Subject: "Trashed", From: Address{"Zed", "zed@x"}},
	}); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]int{
		"from:ada": 1, "to:ada": 0, "to:bo": 1, "from:bo": 0, "cc:cy": 1, "cc:bo": 0, "ada": 1,
		"with:ada": 1, "with:bo": 1, "with:cy": 1, "with:dan": 0, "-with:cy": 0, "with:zed": 0,
		// A thread only in the trash is not shown among the results.
		"trashed": 0, "from:zed": 0,
	} {
		got, err := s.Search("a", ParseQuery(q), 10)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if len(got) != want {
			t.Errorf("%q found %d threads, want %d", q, len(got), want)
		}
	}
}

func TestSearchAlso(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}, {Name: "Trash", Role: RoleTrash}})
	if err := s.AddMessages([]Message{
		{Account: "a", Mailbox: boxes[0].ID, UID: 1, MessageID: "1", Subject: "Invoice", Date: time.Unix(100, 0)},
		{Account: "a", Mailbox: boxes[0].ID, UID: 2, MessageID: "2", Subject: "Lunch", Date: time.Unix(300, 0)},
		{Account: "a", Mailbox: boxes[0].ID, UID: 3, MessageID: "3", Subject: "Other", Date: time.Unix(200, 0), Flags: Seen},
		{Account: "a", Mailbox: boxes[1].ID, UID: 1, MessageID: "4", Subject: "Old", Date: time.Unix(400, 0)},
	}); err != nil {
		t.Fatal(err)
	}
	ids, err := s.IDsOf(boxes[0].ID, []uint32{2, 3})
	if err != nil || len(ids) != 2 {
		t.Fatalf("%v %v", ids, err)
	}
	trash, _ := s.IDsOf(boxes[1].ID, []uint32{1})
	q := ParseQuery("invoice")
	q.Also = append(ids, trash...)
	hits, err := s.Search("a", q, 10)
	if err != nil {
		t.Fatal(err)
	}
	var subjects []string
	for _, h := range hits {
		m, _ := s.ThreadMessages(h.Thread, 0)
		subjects = append(subjects, m[0].Subject)
	}
	// The latest first; the trash's left out as the index's are.
	if !slices.Equal(subjects, []string{"Lunch", "Other", "Invoice"}) {
		t.Errorf("hits %v", subjects)
	}
	q = ParseQuery("invoice is:unread")
	q.Also = ids
	if hits, _ := s.Search("a", q, 10); len(hits) != 2 {
		t.Errorf("unread hits %v", hits)
	}
	if got := Terms(`from:ada "two words" https://x.com/a`); !slices.Equal(got, []Term{{"from", "ada"}, {"", "two words"}, {"", "https://x.com/a"}}) {
		t.Errorf("terms %+v", got)
	}
}

// More messages than SQLite takes placeholders, as a search on the server
// finds in a large mailbox and as choosing the whole of one gives.
func TestManyAtOnce(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}})
	inbox := boxes[0].ID
	if err := s.AddMessages([]Message{{Account: "a", Mailbox: inbox, UID: 40000, MessageID: "1", Subject: "Lunch"}}); err != nil {
		t.Fatal(err)
	}
	uids := make([]uint32, 40000)
	for i := range uids {
		uids[i] = uint32(i + 1)
	}
	ids, err := s.IDsOf(inbox, uids)
	if err != nil || len(ids) != 1 {
		t.Fatalf("ids %v %v", ids, err)
	}
	many := ids
	for i := range 40000 {
		many = append(many, -int64(i)-1)
	}
	q := ParseQuery("invoice")
	q.Also = many
	hits, err := s.Search("a", q, 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits %v %v", hits, err)
	}
	many[0] = hits[0].Thread
	if got, err := s.Targets("a", inbox, many); err != nil || len(got) != 1 {
		t.Errorf("targets %v %v", got, err)
	}
}

// A body fetched for a message the sync removed meanwhile is dropped: the
// next message takes no ID of a removed one, and no body lands on it.
func TestBodyOfRemovedMessage(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}})
	inbox := boxes[0].ID
	s.AddMessages([]Message{{Account: "a", Mailbox: inbox, UID: 1, MessageID: "old", Subject: "old"}})
	msgs, _ := s.WithoutBodies(inbox, time.Time{}, 10)
	old := msgs[0].ID
	if err := s.RemoveUIDs("a", inbox, []uint32{1}); err != nil {
		t.Fatal(err)
	}
	s.AddMessages([]Message{{Account: "a", Mailbox: inbox, UID: 2, MessageID: "new", Subject: "new"}})
	msgs, _ = s.WithoutBodies(inbox, time.Time{}, 10)
	if len(msgs) != 1 || msgs[0].ID == old {
		t.Fatalf("the new message took the removed one's ID: %+v", msgs)
	}
	if err := s.SaveBody("a", old, Body{Text: "stale body"}, nil, "stale body", "stale body"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Body(old); ok {
		t.Error("the removed message has a body")
	}
	if got, _ := s.Search("a", ParseQuery("stale"), 10); len(got) != 0 {
		t.Errorf("the body is found: %v", got)
	}
}

func TestRenameMailboxWithChildren(t *testing.T) {
	s := open(t)
	if _, err := s.SetMailboxes("a", []Mailbox{{Name: "项目", Delim: "/"}, {Name: "项目/甲", Delim: "/"}, {Name: "项目/甲/一", Delim: "/"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameMailbox("a", "项目", "工程"); err != nil {
		t.Fatal(err)
	}
	boxes, _ := s.Mailboxes("a")
	var names []string
	for _, b := range boxes {
		names = append(names, b.Name)
	}
	if want := []string{"工程", "工程/甲", "工程/甲/一"}; !slices.Equal(names, want) {
		t.Errorf("%q, want %q", names, want)
	}
}

func TestThreadsOfSeveralMailboxes(t *testing.T) {
	s := open(t)
	a, err := s.SetMailboxes("a", []Mailbox{{Name: "Drafts", Role: RoleDrafts}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.SetMailboxes("b", []Mailbox{{Name: "Drafts", Role: RoleDrafts}})
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := s.AddMessages([]Message{
		{Account: "a", Mailbox: a[0].ID, UID: 1, MessageID: "a1@x", Date: day, Subject: "Oldest", Flags: Seen | Draft},
		{Account: "b", Mailbox: b[0].ID, UID: 1, MessageID: "b1@x", Date: day.Add(time.Hour), Subject: "Between", Flags: Seen | Draft},
		{Account: "a", Mailbox: a[0].ID, UID: 2, MessageID: "a2@x", Date: day.Add(2 * time.Hour), Subject: "Newest", Flags: Seen | Draft},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ThreadsOf([]int64{a[0].ID, b[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	var from []int64
	for _, p := range got {
		from = append(from, p.Mailbox)
	}
	// By date across the accounts, not one account's after the other's.
	if want := []int64{a[0].ID, b[0].ID, a[0].ID}; !slices.Equal(from, want) {
		t.Errorf("mailboxes %v, want %v", from, want)
	}
	boxes, err := s.Mailboxes("a")
	if err != nil {
		t.Fatal(err)
	}
	if boxes[0].Threads != 2 {
		t.Errorf("threads %d", boxes[0].Threads)
	}
}

// A search narrowed to mailboxes, which may be the trash, and to dates.
func TestSearchScope(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}, {Name: "Trash", Role: RoleTrash}})
	inbox, trash := boxes[0].ID, boxes[1].ID
	day := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	if err := s.AddMessages([]Message{
		{Account: "a", Mailbox: inbox, UID: 1, MessageID: "1", Date: day, Subject: "Plan"},
		{Account: "a", Mailbox: inbox, UID: 2, MessageID: "2", Date: day.Add(48 * time.Hour), Subject: "Plan B"},
		{Account: "a", Mailbox: trash, UID: 1, MessageID: "3", Date: day.Add(24 * time.Hour), Subject: "Plan C"},
	}); err != nil {
		t.Fatal(err)
	}
	words := ParseQuery("plan")
	inTrash := words
	inTrash.Mailboxes = []int64{trash}
	for name, c := range map[string]struct {
		q    Query
		want int
	}{
		"words":           {words, 2},
		"words in trash":  {inTrash, 1},
		"inbox":           {Query{Mailboxes: []int64{inbox}}, 2},
		"since":           {Query{Since: day.Add(time.Hour)}, 1},
		"until":           {Query{Until: day.Add(time.Hour)}, 1},
		"since and until": {Query{Since: day.Add(time.Hour), Until: day.Add(30 * time.Hour), Mailboxes: []int64{inbox, trash}}, 1},
		"nothing":         {Query{}, 0},
	} {
		if got, err := s.Search("a", c.q, 10); err != nil || len(got) != c.want {
			t.Errorf("%s: %d threads, want %d (%v)", name, len(got), c.want, err)
		}
	}
}

// A reader in another process finds what Fumi writes, cannot write, and
// leaves a cache it cannot read as it is.
func TestOpenReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	if _, err := OpenReadOnly(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("no cache: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the reader made a cache")
	}
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	boxes, _ := w.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}})
	if err := w.AddMessages([]Message{{Account: "a", Mailbox: boxes[0].ID, UID: 1, MessageID: "1", Subject: "Hello"}}); err != nil {
		t.Fatal(err)
	}
	r, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.Search("a", ParseQuery("hello"), 10); err != nil || len(got) != 1 {
		t.Errorf("found %v, %v", got, err)
	}
	if err := w.AddMessages([]Message{{Account: "a", Mailbox: boxes[0].ID, UID: 2, MessageID: "2", Subject: "Hello again"}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Search("a", ParseQuery("again"), 10); len(got) != 1 {
		t.Error("the reader misses what was written after it opened")
	}
	if err := r.r.exec("DELETE FROM messages"); err == nil {
		t.Error("the reader deleted messages")
	}
	r.Close()
	w.Close()

	// Another schema's stays as it is, whoever opens it.
	setVersion := func(v int64) {
		t.Helper()
		db, err := sqlite3.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", v)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		version        int64
		open, readOnly error
	}{{base - 1, ErrOlder, ErrOlder}, {base, nil, ErrOlder}, {version + 1, ErrNewer, ErrNewer}} {
		setVersion(c.version)
		before, _ := os.ReadFile(path)
		if _, err := OpenReadOnly(path); !errors.Is(err, c.readOnly) {
			t.Errorf("schema %d read only: %v", c.version, err)
		}
		if c.open != nil {
			if _, err := Open(path); !errors.Is(err, c.open) {
				t.Errorf("schema %d: %v", c.version, err)
			}
		}
		if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
			t.Errorf("a cache of schema %d changed", c.version)
		}
	}
}

// A damaged cache is told apart from one that did not open for another
// reason, and stays for the user to decide on.
func TestDamaged(t *testing.T) {
	garbage := bytes.Repeat([]byte("not a database. "), 1024)
	path := filepath.Join(t.TempDir(), "cache.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	broken, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The header stands, the schema after it does not.
	copy(broken[100:4096], garbage)
	for name, b := range map[string][]byte{"garbage": garbage, "broken schema": broken} {
		path := filepath.Join(t.TempDir(), "cache.db")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := OpenReadOnly(path); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s read only: %v", name, err)
		}
		if after, _ := os.ReadFile(path); !bytes.Equal(b, after) {
			t.Errorf("%s: the file changed", name)
		}
	}
	if _, err := Open(t.TempDir()); err == nil || errors.Is(err, ErrDamaged) {
		t.Errorf("a folder: %v", err)
	}
}

// A cache an earlier Fumi kept is upgraded with all it holds: the mail,
// its bodies and what is still to be done on the server.
func TestUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	db, err := sqlite3.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := fts5.Register(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(schema + `PRAGMA user_version = 9;
		INSERT INTO mailboxes (id, account, name, delim, role, attrs, cursor) VALUES (1, 'a', 'INBOX', '/', 'inbox', '', 'here');
		INSERT INTO messages (id, account, mailbox, uid, message_id, thread, date, subject, from_name, from_addr, recipients, in_reply_to,
			refs, flags, size, structure, attachments, has_body, list_unsubscribe, kind)
			VALUES (7, 'a', 1, 1, 'm1', 1, 1000, 'Hello', '', 'bo@x', '{}', '', '', 0, 1, '{}', 0, 1, '', 0);
		INSERT INTO bodies VALUES (7, 'text', '', '');
		INSERT INTO ops (account, message, kind, flag, set_, dest, due) VALUES ('a', 7, 0, 1, 1, 0, 0);`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	// Opened twice: an upgrade is made once.
	for i := range 2 {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if s.Raised != (i == 0) {
			t.Errorf("open %d: raised %v", i, s.Raised)
		}
		if boxes, _ := s.Mailboxes("a"); len(boxes) != 1 || boxes[0].Cursor != "here" {
			t.Errorf("mailboxes %+v", boxes)
		}
		if m, ok, err := s.Message(7); err != nil || !ok || m.Subject != "Hello" {
			t.Errorf("message %+v %v %v", m, ok, err)
		}
		if b, ok, _ := s.Body(7); !ok || b.Text != "text" {
			t.Errorf("body %+v %v", b, ok)
		}
		if ops, err := s.DueOps("a", time.Now()); err != nil || len(ops) != 1 {
			t.Errorf("ops %+v %v", ops, err)
		}
		if err := s.SetRemoteDraft("a", "d1@x", "r1", "18c"); err != nil {
			t.Error(err)
		}
		if id, err := s.RemoteDraft("a", "d1@x"); err != nil || id != "r1" {
			t.Errorf("draft %q %v", id, err)
		}
		s.Close()
	}
}

// What shipped stays as it is: caches in use were made by it. A change to
// the schema is one more upgrade, and one more line here.
func TestSchemaStays(t *testing.T) {
	want := []string{
		"6eeb8c1d2f5c3cce",
		"cfbc4896e1bf7020",
	}
	if len(want) != len(upgrades)+1 {
		t.Fatalf("%d hashes for the schema and %d upgrades", len(want), len(upgrades))
	}
	for i, sql := range append([]string{schema}, upgrades...) {
		if got := fmt.Sprintf("%x", sha256.Sum256([]byte(sql)))[:16]; got != want[i] {
			t.Errorf("schema %d is %s, was %s", base+i, got, want[i])
		}
	}
}

// What names a message of a cache given up, as a reply waiting in the
// outbox, names none of the next.
func TestIDsOfNextCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	add := func() int64 {
		t.Helper()
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}})
		msgs := []Message{{Account: "a", Mailbox: boxes[0].ID, UID: 1, MessageID: "1"}}
		if err := s.AddMessages(msgs); err != nil {
			t.Fatal(err)
		}
		return msgs[0].ID
	}
	first := add()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if next := add(); next <= first {
		t.Errorf("the next cache begins at %d, the first at %d", next, first)
	}
}

// An upgrade that fails leaves the cache as it was, for the next start.
func TestUpgradeFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	was, wasVersion := upgrades, version
	defer func() { upgrades, version = was, wasVersion }()
	upgrades = append(slices.Clone(was), "DELETE FROM mailboxes; SELECT nothing;")
	version++
	if _, err := Open(path); err == nil {
		t.Fatal("the broken upgrade went through")
	}
	upgrades, version = was, wasVersion
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if boxes, _ := s.Mailboxes("a"); len(boxes) != 1 {
		t.Errorf("mailboxes after a failed upgrade: %+v", boxes)
	}
}

// Stores opening a closed cache at once, each with connections of its
// own as in processes of their own, wait for each other's locks: Fumi's
// and those of readers.
func TestOpenAtOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}})
	if err := s.AddMessages([]Message{{Account: "a", Mailbox: boxes[0].ID, UID: 1, MessageID: "1", Subject: "Hello"}}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	for range 20 {
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for i := range 8 {
			wg.Go(func() {
				open := OpenReadOnly
				if i%2 == 0 {
					open = Open
				}
				s, err := open(path)
				if err == nil {
					_, err = s.Search("a", ParseQuery("hello"), 10)
					s.Close()
				}
				if err != nil {
					errs <- err
				}
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
	}
}

// What reaches a closed store, as a search finishing while Fumi quits,
// fails without touching SQLite.
func TestClosedStore(t *testing.T) {
	s := open(t)
	s.Close()
	if _, err := s.Oldest(); !errors.Is(err, ErrClosed) {
		t.Errorf("Oldest: %v", err)
	}
	if err := s.DropBodies([]int64{1}); !errors.Is(err, ErrClosed) {
		t.Errorf("DropBodies: %v", err)
	}
	if err := s.Compact(); !errors.Is(err, ErrClosed) {
		t.Errorf("Compact: %v", err)
	}
}

// A mailbox the server renamed, known by its remote ID, keeps its ID and
// messages.
func TestMailboxRenamedOnServer(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "Projects", Remote: "L1"}})
	s.AddMessages([]Message{{Account: "a", Mailbox: boxes[0].ID, UID: 1, MessageID: "1"}})
	got, err := s.SetMailboxes("a", []Mailbox{{Name: "Work", Remote: "L1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != boxes[0].ID || got[0].Name != "Work" {
		t.Fatalf("mailboxes %+v, was %+v", got, boxes)
	}
	if uids, _ := s.UIDs(got[0].ID); len(uids) != 1 {
		t.Errorf("messages %v", uids)
	}
}
