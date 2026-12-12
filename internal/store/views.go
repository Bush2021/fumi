package store

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
)

// Threads returns the threads with messages in a mailbox, the latest first.
func (s *Store) Threads(mailbox int64) ([]int64, error) {
	var ids []int64
	err := s.r.query("SELECT thread FROM mailbox_threads WHERE mailbox = ? ORDER BY date DESC",
		[]any{mailbox}, func(st *sqlite3.Stmt) { ids = append(ids, st.ColumnInt64(0)) })
	return ids, err
}

// Placed is a thread of a list of several mailboxes, and the mailbox it
// is listed from.
type Placed struct {
	Thread, Mailbox int64
}

// ThreadsOf returns the threads of several mailboxes, the latest first.
func (s *Store) ThreadsOf(mailboxes []int64) ([]Placed, error) {
	var out []Placed
	err := s.r.query("SELECT thread, mailbox FROM mailbox_threads WHERE mailbox IN ("+placeholders(len(mailboxes))+") ORDER BY date DESC",
		anys(mailboxes), func(st *sqlite3.Stmt) { out = append(out, Placed{st.ColumnInt64(0), st.ColumnInt64(1)}) })
	return out, err
}

// ThreadRow is what a list shows of a thread.
type ThreadRow struct {
	Thread      int64
	Subject     string
	Senders     []string // in the order they wrote, "" for the account's own
	Snippet     string
	Date        time.Time // the latest message's in the mailbox
	Count       int
	Unread      bool
	Flagged     bool
	Attachments bool
	// Files are the files its messages carry, in the order they first
	// came, each name once: a file sent again, as a revised draft, is
	// the latest message's copy.
	Files  []File
	Latest int64 // the latest message's ID
	Draft  bool  // a reply to it waits in the Drafts mailbox
	// From and FromName are the address and the name of its latest
	// sender but the account.
	From, FromName string
	// To names those the latest message of the account's Sent or Drafts
	// mailbox went to.
	To []string
}

// File is a file a message carries, by the message's ID and the path of
// its part.
type File struct {
	Name    string
	Message int64
	Path    []int
}

// ThreadRows returns what a list of a mailbox shows of threads: their
// messages there and in the account's sent mailboxes, which hold the
// replies. With mailbox 0, as for the results of a search, the messages
// are those of every mailbox of the account but the trash and the junk.
func (s *Store) ThreadRows(account string, mailbox int64, threads []int64) (map[int64]ThreadRow, error) {
	rows := map[int64]ThreadRow{}
	if len(threads) == 0 {
		return rows, nil
	}
	scope := "(m.mailbox = ? OR (x.role IN ('sent', 'drafts') AND x.account = ?))"
	args := []any{mailbox, account}
	if mailbox == 0 {
		scope = "(x.account = ? AND x.role NOT IN ('trash', 'junk'))"
		args = []any{account}
	}
	args = append(args, anys(threads)...)
	ids := map[int64]map[string]bool{}
	latest := map[int64]time.Time{}
	err := s.r.query(`SELECT m.thread, m.mailbox, m.message_id, m.date, m.subject, m.from_name, m.from_addr, m.flags,
		m.attachments, m.snippet, x.role, m.id, m.recipients, m.structure
		FROM messages m JOIN mailboxes x ON x.id = m.mailbox
		WHERE `+scope+` AND `+visible+` AND m.thread IN (`+placeholders(len(threads))+`) ORDER BY m.date`, args, func(st *sqlite3.Stmt) {
		t := st.ColumnInt64(0)
		r, ok := rows[t]
		if !ok {
			r = ThreadRow{Thread: t, Subject: st.ColumnText(4)}
			ids[t] = map[string]bool{}
		}
		if role := st.ColumnText(10); role == RoleSent || role == RoleDrafts {
			var rcpt Recipients
			json.Unmarshal(st.ColumnRawText(12), &rcpt)
			r.To = r.To[:0:0]
			for _, a := range rcpt.To {
				r.To = append(r.To, a.Label())
			}
		}
		if st.ColumnText(10) == RoleDrafts && st.ColumnInt64(1) != mailbox {
			r.Draft = true
			if mailbox != 0 {
				rows[t] = r
				return
			}
		}
		inMailbox := st.ColumnInt64(1) == mailbox || (mailbox == 0 && st.ColumnText(10) != RoleSent)
		mid := st.ColumnText(2)
		if mid == "" || !ids[t][mid] {
			if mid != "" {
				ids[t][mid] = true
			}
			r.Count++
			sender := st.ColumnText(5)
			if sender == "" {
				sender = st.ColumnText(6)
			}
			if st.ColumnText(10) == RoleSent {
				sender = ""
			} else {
				r.From, r.FromName = st.ColumnText(6), sender
			}
			if !slices.Contains(r.Senders, sender) {
				r.Senders = append(r.Senders, sender)
			}
		}
		flags := Flags(st.ColumnInt64(7))
		if inMailbox {
			r.Date = time.Unix(st.ColumnInt64(3), 0)
			r.Unread = r.Unread || flags&Seen == 0
		}
		r.Flagged = r.Flagged || flags&Flagged != 0
		if st.ColumnBool(8) {
			r.Attachments = true
			var parts struct {
				Attachments []struct {
					Name string
					Path []int
				}
			}
			json.Unmarshal(st.ColumnRawText(13), &parts)
			for _, p := range parts.Attachments {
				if p.Name == "" {
					continue
				}
				f := File{Name: p.Name, Message: st.ColumnInt64(11), Path: p.Path}
				if i := slices.IndexFunc(r.Files, func(x File) bool { return x.Name == p.Name }); i >= 0 {
					r.Files = slices.Clone(r.Files)
					r.Files[i] = f
				} else {
					r.Files = append(r.Files, f)
				}
			}
		}
		if sn := st.ColumnText(9); sn != "" {
			r.Snippet = sn
		}
		r.Latest = st.ColumnInt64(11)
		latest[t] = time.Unix(st.ColumnInt64(3), 0)
		rows[t] = r
	})
	// A thread of only mail sent, as a search finds, dates from it.
	for t, r := range rows {
		if r.Date.IsZero() {
			r.Date = latest[t]
			rows[t] = r
		}
	}
	return rows, err
}

// ThreadMessages returns a thread's messages, the earliest first: one of
// each, the copy in mailbox when there is one, and none of the trash or
// the junk unless mailbox is one of those.
func (s *Store) ThreadMessages(thread, mailbox int64) ([]Message, error) {
	var role string
	s.r.query("SELECT role FROM mailboxes WHERE id = ?", []any{mailbox}, func(st *sqlite3.Stmt) { role = st.ColumnText(0) })
	hidden := role != RoleTrash && role != RoleJunk
	var msgs []Message
	byID := map[string]int{}
	err := s.r.query("SELECT "+prefixed("m.", messageColumns)+", x.role FROM messages m JOIN mailboxes x ON x.id = m.mailbox "+
		"WHERE m.thread = ? AND "+visible+" ORDER BY m.date, m.id", []any{thread}, func(st *sqlite3.Stmt) {
		r := st.ColumnText(21)
		if hidden && (r == RoleTrash || r == RoleJunk) {
			return
		}
		m := scanMessage(st)
		if m.MessageID != "" {
			if i, ok := byID[m.MessageID]; ok {
				if m.Mailbox == mailbox {
					msgs[i] = m
				}
				return
			}
			byID[m.MessageID] = len(msgs)
		}
		msgs = append(msgs, m)
	})
	return msgs, err
}

func prefixed(p, columns string) string {
	return p + strings.ReplaceAll(columns, ", ", ", "+p)
}
