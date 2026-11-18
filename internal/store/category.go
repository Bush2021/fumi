package store

import (
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
)

// Kind is what a message's sender and headers tell of who wrote it.
type Kind uint8

const (
	KindPerson    Kind = iota
	KindAutomated      // a machine's notice: a receipt, an alert, a build
	KindBulk           // a newsletter or a mailing list
)

// KindOf tells a message's kind from its sender's address and the header
// fields that mark mail sent in bulk or by a machine.
func KindOf(from, listUnsubscribe, listID, precedence, autoSubmitted string) Kind {
	if a := strings.ToLower(strings.TrimSpace(autoSubmitted)); a != "" && a != "no" {
		return KindAutomated
	}
	local, _, _ := strings.Cut(strings.ToLower(from), "@")
	for _, w := range []string{"notification", "notify", "alert", "mailer-daemon", "postmaster", "bounce"} {
		if strings.Contains(local, w) {
			return KindAutomated
		}
	}
	p := strings.ToLower(strings.TrimSpace(precedence))
	if listUnsubscribe != "" || listID != "" || p == "bulk" || p == "list" || p == "junk" {
		return KindBulk
	}
	for _, w := range []string{"noreply", "no-reply", "no_reply", "donotreply", "do-not-reply", "do_not_reply"} {
		if strings.Contains(local, w) {
			return KindAutomated
		}
	}
	return KindPerson
}

// Category is a tab of the inbox.
type Category uint8

const (
	Important     Category = iota // people the account writes to
	Notifications                 // what machines send
	Newsletters                   // newsletters and mailing lists
	Other                         // people the account has not written to
)

// InboxThread is what decides a thread's tab: its latest message in the
// mailbox.
type InboxThread struct {
	Thread int64
	Date   time.Time // the latest message's
	From   string    // the latest message's sender
	Kind   Kind
	Known  bool // the account wrote to the sender, or in the thread
	Unread bool
}

// Category is the thread's tab, before any choice of the user's.
func (t InboxThread) Category() Category {
	switch {
	case t.Known:
		return Important
	case t.Kind == KindAutomated:
		return Notifications
	case t.Kind == KindBulk:
		return Newsletters
	}
	return Other
}

// Arrival is a message that came into an inbox, with what decides its
// tab.
type Arrival struct {
	InboxThread
	ID      int64
	Account string
	Mailbox int64
	Name    string // the sender's
	Subject string
}

// LastMessage is the ID of the message the cache added last.
func (s *Store) LastMessage() (int64, error) {
	var id int64
	err := s.r.query("SELECT coalesce(max(id), 0) FROM messages", nil, func(st *sqlite3.Stmt) { id = st.ColumnInt64(0) })
	return id, err
}

// Arrivals returns the unread messages of inboxes the cache added after
// the message after, the latest first, at most limit of them.
func (s *Store) Arrivals(after int64, limit int) ([]Arrival, error) {
	var out []Arrival
	err := s.r.query(`SELECT m.id, m.account, m.mailbox, m.thread, m.date, m.from_name, m.from_addr, m.subject, m.kind,
			EXISTS (SELECT 1 FROM correspondents c WHERE c.account = m.account AND c.addr = m.from_addr)
			OR EXISTS (SELECT 1 FROM messages s JOIN mailboxes y ON y.id = s.mailbox WHERE s.thread = m.thread AND y.role = 'sent')
		FROM messages m JOIN mailboxes x ON x.id = m.mailbox
		WHERE m.id > ? AND x.role = 'inbox' AND m.flags & 1 = 0 AND `+visible+` ORDER BY m.date DESC LIMIT ?`,
		[]any{after, limit}, func(st *sqlite3.Stmt) {
			out = append(out, Arrival{
				Thread: st.ColumnInt64(3), Date: time.Unix(st.ColumnInt64(4), 0), From: st.ColumnText(6),
				Kind: Kind(st.ColumnInt(8)), Known: st.ColumnBool(9), Unread: true,
				ID: st.ColumnInt64(0), Account: st.ColumnText(1), Mailbox: st.ColumnInt64(2), Name: st.ColumnText(5), Subject: st.ColumnText(7),
			})
		})
	return out, err
}

// InboxThreads returns the threads with messages in a mailbox, the latest
// first, with what decides their tab; only those with unread messages
// there when unread is true.
func (s *Store) InboxThreads(account string, mailbox int64, unread bool) ([]InboxThread, error) {
	var out []InboxThread
	only := ""
	args := []any{mailbox, account, mailbox}
	if unread {
		only = " AND m.thread IN (SELECT m.thread FROM messages m WHERE m.mailbox = ? AND m.flags & 1 = 0 AND " + visible + ")"
		args = []any{mailbox, mailbox, account, mailbox}
	}
	// SQLite takes the bare columns of the row max() chose.
	err := s.r.query(`WITH latest AS (
			SELECT m.thread, max(m.date) AS d, m.from_addr AS f, m.kind AS k FROM messages m
			WHERE m.mailbox = ? AND `+visible+only+` GROUP BY m.thread)
		SELECT l.thread, l.f, l.k, l.d,
			EXISTS (SELECT 1 FROM correspondents c WHERE c.account = ? AND c.addr = l.f)
			OR EXISTS (SELECT 1 FROM messages s JOIN mailboxes x ON x.id = s.mailbox WHERE s.thread = l.thread AND x.role = 'sent'),
			EXISTS (SELECT 1 FROM messages m WHERE m.thread = l.thread AND m.mailbox = ? AND m.flags & 1 = 0 AND `+visible+`)
		FROM latest l ORDER BY l.d DESC`, args, func(st *sqlite3.Stmt) {
		out = append(out, InboxThread{Thread: st.ColumnInt64(0), From: st.ColumnText(1), Kind: Kind(st.ColumnInt(2)),
			Date: time.Unix(st.ColumnInt64(3), 0), Known: st.ColumnBool(4), Unread: st.ColumnBool(5)})
	})
	return out, err
}
