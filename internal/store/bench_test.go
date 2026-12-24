package store

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"
)

// BenchmarkLarge reads a cache of 100,000 messages with their text, as the
// window does while its user works. The README quotes it.
func BenchmarkLarge(b *testing.B) {
	path := filepath.Join(b.TempDir(), "cache.db")
	s, err := Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { s.Close() }()
	inbox := fillLarge(b, s)
	threads, err := s.Threads(inbox)
	if err != nil {
		b.Fatal(err)
	}
	b.Logf("%d messages in %d threads", 100_000, len(threads))

	b.Run("open", func(b *testing.B) {
		for b.Loop() {
			o, err := Open(path)
			if err != nil {
				b.Fatal(err)
			}
			o.Close()
		}
	})
	b.Run("threads", func(b *testing.B) {
		for b.Loop() {
			if _, err := s.InboxThreads("a", inbox, false); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("rows", func(b *testing.B) {
		for b.Loop() {
			if _, err := s.ThreadRows("a", inbox, threads[:50]); err != nil {
				b.Fatal(err)
			}
		}
	})
	for _, q := range []string{word(40), word(900), word(300) + " " + word(301), "from:" + word(7), "is:unread " + word(60)} {
		b.Run("search "+q, func(b *testing.B) {
			for b.Loop() {
				hits, err := s.Search("a", ParseQuery(q), 1000)
				if err != nil {
					b.Fatal(err)
				}
				b.ReportMetric(float64(len(hits)), "hits")
			}
		})
	}
}

// word is the nth of the words the messages are made of, the commonest
// first.
func word(n int) string {
	w := make([]byte, 0, 8)
	for x := uint32(n+1) * 2654435761; len(w) < 4+n%5; x = x*1664525 + 1013904223 {
		w = append(w, 'a'+byte(x>>24)%26)
	}
	return string(w)
}

// fillLarge puts 100,000 made-up messages, two in five of which answer an
// earlier one, in an inbox, and returns it.
func fillLarge(b *testing.B, s *Store) int64 {
	boxes, err := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}, {Name: "Sent", Role: RoleSent}})
	if err != nil {
		b.Fatal(err)
	}
	inbox := boxes[0].ID
	r := rand.New(rand.NewPCG(1, 2))
	zipf := rand.NewZipf(r, 1.1, 8, 20_000)
	words := func(n int) string {
		out := make([]string, n)
		for i := range out {
			out[i] = word(int(zipf.Uint64()))
		}
		return strings.Join(out, " ")
	}
	start := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	const batch = 5000
	for n := 0; n < 100_000; n += batch {
		msgs := make([]Message, batch)
		for i := range msgs {
			k := n + i
			who := word(r.IntN(2000))
			msgs[i] = Message{
				Account: "a", Mailbox: inbox, UID: uint32(k + 1), MessageID: fmt.Sprintf("%d@example.com", k),
				Subject: words(6), Snippet: words(20), Date: start.Add(time.Duration(k) * 30 * time.Minute),
				From: Address{Name: who, Addr: who + "@example.com"},
			}
			if r.IntN(10) != 0 {
				msgs[i].Flags = Seen
			}
			if k > 0 && r.IntN(5) < 2 {
				msgs[i].InReplyTo = fmt.Sprintf("%d@example.com", max(0, k-1-r.IntN(200)))
			}
		}
		if err := s.AddMessages(msgs); err != nil {
			b.Fatal(err)
		}
	}
	// The bodies, as SaveBody keeps them, in one transaction for speed.
	err = s.tx(func(c *conn) error {
		ids, msgs := []int64{}, []Message{}
		if err := c.queryLocked("SELECT id, subject, from_name, from_addr FROM messages ORDER BY uid", nil, func(st *sqlite3.Stmt) {
			ids = append(ids, st.ColumnInt64(0))
			msgs = append(msgs, Message{Subject: st.ColumnText(1), From: Address{Name: st.ColumnText(2), Addr: st.ColumnText(3)}})
		}); err != nil {
			return err
		}
		for i, id := range ids {
			text := words(120)
			if err := c.exec("INSERT INTO bodies VALUES (?, ?, '', '')", id, text); err != nil {
				return err
			}
			if err := c.exec("UPDATE messages SET has_body = 1 WHERE id = ?", id); err != nil {
				return err
			}
			if err := c.exec("DELETE FROM search WHERE rowid = ?", id); err != nil {
				return err
			}
			if err := c.index(id, &msgs[i], text); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	return inbox
}
