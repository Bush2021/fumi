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
	Important     Category = iota // people, and anyone the account writes to
	Notifications                 // what machines send
	Newsletters                   // newsletters and mailing lists
	Other                         // senders the user put there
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
	return Important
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
	// Read once rather than looked up for each of thousands of threads.
	wrote := map[string]bool{}
	err := s.r.query("SELECT addr FROM correspondents WHERE account = ?", []any{account}, func(st *sqlite3.Stmt) { wrote[st.ColumnText(0)] = true })
	if err != nil {
		return nil, err
	}
	replied := map[int64]bool{}
	err = s.r.query("SELECT t.thread FROM mailbox_threads t JOIN mailboxes x ON x.id = t.mailbox WHERE x.account = ? AND x.role = 'sent'",
		[]any{account}, func(st *sqlite3.Stmt) { replied[st.ColumnInt64(0)] = true })
	if err != nil {
		return nil, err
	}
	only := ""
	if unread {
		only = " AND unread > 0"
	}
	var out []InboxThread
	err = s.r.query("SELECT thread, from_addr, kind, date, unread > 0 FROM mailbox_threads WHERE mailbox = ?"+only+" ORDER BY date DESC",
		[]any{mailbox}, func(st *sqlite3.Stmt) {
			t := InboxThread{Thread: st.ColumnInt64(0), From: st.ColumnText(1), Kind: Kind(st.ColumnInt(2)),
				Date: time.Unix(st.ColumnInt64(3), 0), Unread: st.ColumnBool(4)}
			t.Known = wrote[t.From] || replied[t.Thread]
			out = append(out, t)
		})
	return out, err
}
