package store

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"

	"github.com/Bush2021/fumi/internal/mailmime"
)

// Flags are a message's IMAP system flags.
type Flags uint8

const (
	Seen Flags = 1 << iota
	Flagged
	Answered
	Draft
	Deleted
)

// Address is a sender or a recipient.
type Address struct {
	Name, Addr string
}

// Label is the name to show, or the address without one.
func (a Address) Label() string {
	if a.Name != "" {
		return a.Name
	}
	return a.Addr
}

// Recipients are a message's To, Cc and Bcc. Bcc is known only of the
// messages the account wrote, as drafts.
type Recipients struct {
	To, Cc, Bcc, ReplyTo []Address
}

// Message is what the cache keeps of a message in a mailbox. The same
// message in two mailboxes is two of them, with one MessageID.
type Message struct {
	ID         int64
	Account    string
	Mailbox    int64
	UID        uint32
	MessageID  string // without angle brackets; empty when it has none
	Thread     int64
	Date       time.Time
	Subject    string
	From       Address
	Recipients Recipients
	InReplyTo  string
	References []string
	Flags      Flags
	Size       uint32
	Structure  mailmime.Structure
	Snippet    string
	HasBody    bool
	// ListUnsubscribe is the List-Unsubscribe header of a mailing list's
	// message.
	ListUnsubscribe string
	// OneClick tells a List-Unsubscribe-Post field (RFC 8058).
	OneClick bool
	Kind     Kind
	// Remote is the server's ID of the message, for the backends that name
	// messages by IDs rather than UIDs, whose UID is 0.
	Remote string
	// Attached tells a message the server says has attachments, before its
	// structure is known.
	Attached bool
}

// AddMessages adds messages to their mailboxes, joining each to the
// thread of the messages it refers to or that refer to it. A message whose
// mailbox and UID the cache has replaces it.
func (s *Store) AddMessages(msgs []Message) error {
	if len(msgs) == 0 {
		return nil
	}
	err := s.tx(func(c *conn) error {
		for i := range msgs {
			if err := addMessage(c, &msgs[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.changed(Change{Account: msgs[0].Account, Mailboxes: mailboxesOf(msgs)})
	}
	return err
}

func mailboxesOf(msgs []Message) []int64 {
	var ids []int64
	for _, m := range msgs {
		if len(ids) == 0 || ids[len(ids)-1] != m.Mailbox {
			ids = append(ids, m.Mailbox)
		}
	}
	return ids
}

func addMessage(c *conn, m *Message) error {
	if m.Remote != "" && m.Flags&Draft != 0 {
		// A draft Fumi saved keeps the Message-ID Fumi knows it by.
		if err := c.queryLocked("SELECT message_id FROM remote_drafts WHERE account = ? AND remote = ?", []any{m.Account, m.Remote},
			func(st *sqlite3.Stmt) { m.MessageID = st.ColumnText(0) }); err != nil {
			return err
		}
	}
	ids := make([]string, 0, len(m.References)+2)
	seen := map[string]bool{}
	for _, id := range append([]string{m.MessageID, m.InReplyTo}, m.References...) {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	args := append([]any{m.Account}, anys(ids)...)
	var threads []int64
	err := c.queryLocked("SELECT DISTINCT thread FROM thread_ids WHERE account = ? AND message_id IN ("+placeholders(len(ids))+") ORDER BY thread",
		args, func(st *sqlite3.Stmt) { threads = append(threads, st.ColumnInt64(0)) })
	if err != nil {
		return err
	}
	switch {
	case len(threads) == 0:
		if err := c.exec("UPDATE meta SET value = value + 1 WHERE key = 'thread'"); err != nil {
			return err
		}
		if err := c.queryLocked("SELECT value FROM meta WHERE key = 'thread'", nil, func(st *sqlite3.Stmt) { m.Thread = st.ColumnInt64(0) }); err != nil {
			return err
		}
	default:
		m.Thread = threads[0]
		if others := threads[1:]; len(others) > 0 {
			args := append([]any{m.Thread}, anys(others)...)
			if err := c.exec("UPDATE messages SET thread = ? WHERE thread IN ("+placeholders(len(others))+")", args...); err != nil {
				return err
			}
			if err := c.exec("UPDATE thread_ids SET thread = ? WHERE thread IN ("+placeholders(len(others))+")", args...); err != nil {
				return err
			}
		}
	}
	for _, id := range ids {
		if err := c.exec("INSERT OR IGNORE INTO thread_ids VALUES (?, ?, ?)", m.Account, id, m.Thread); err != nil {
			return err
		}
	}
	// A delete of its own, so that the triggers and the cascades run.
	if err := c.exec("DELETE FROM messages WHERE mailbox = ? AND uid = ? AND remote = ?", m.Mailbox, m.UID, m.Remote); err != nil {
		return err
	}
	rcpt, _ := json.Marshal(m.Recipients)
	structure, _ := json.Marshal(m.Structure)
	err = c.exec(`INSERT INTO messages (account, mailbox, uid, message_id, thread, date, subject, from_name, from_addr,
		recipients, in_reply_to, refs, flags, size, structure, attachments, snippet, has_body, list_unsubscribe, one_click, kind, remote)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.Account, m.Mailbox, m.UID, m.MessageID, m.Thread, m.Date.Unix(), m.Subject, m.From.Name, m.From.Addr,
		string(rcpt), m.InReplyTo, strings.Join(m.References, " "), int64(m.Flags), m.Size, string(structure),
		len(m.Structure.Attachments) > 0 || m.Attached, m.Snippet, m.HasBody, m.ListUnsubscribe, m.OneClick, int(m.Kind), m.Remote)
	if err != nil {
		return err
	}
	m.ID = c.db.LastInsertRowID()
	var role string
	if err := c.queryLocked("SELECT role FROM mailboxes WHERE id = ?", []any{m.Mailbox}, func(st *sqlite3.Stmt) { role = st.ColumnText(0) }); err != nil {
		return err
	}
	if role == RoleSent {
		for _, r := range append(m.Recipients.To, m.Recipients.Cc...) {
			if err := c.exec("INSERT OR IGNORE INTO correspondents VALUES (?, ?)", m.Account, strings.ToLower(r.Addr)); err != nil {
				return err
			}
		}
	}
	return c.index(m.ID, m, m.Snippet)
}

// index puts a message in the search index, with words of its body.
func (c *conn) index(id int64, m *Message, words string) error {
	return c.exec("INSERT INTO search (rowid, subject, sender, recipient, cc, body) VALUES (?, ?, ?, ?, ?, ?)",
		id, indexText(m.Subject), indexText(addressText(m.From)), indexText(addressText(m.Recipients.To...)),
		indexText(addressText(m.Recipients.Cc...)), indexText(words))
}

func addressText(list ...Address) string {
	var b strings.Builder
	for _, a := range list {
		b.WriteString(a.Name + " " + a.Addr + " ")
	}
	return b.String()
}

func anys[T any](v []T) []any {
	out := make([]any, len(v))
	for i := range v {
		out[i] = v[i]
	}
	return out
}

// UIDs returns the UIDs the cache has of a mailbox, in ascending order.
func (s *Store) UIDs(mailbox int64) ([]uint32, error) {
	var uids []uint32
	err := s.r.query("SELECT uid FROM messages WHERE mailbox = ? ORDER BY uid", []any{mailbox},
		func(st *sqlite3.Stmt) { uids = append(uids, uint32(st.ColumnInt64(0))) })
	return uids, err
}

// IDsOf returns the cache's IDs of messages of a mailbox, by UID.
func (s *Store) IDsOf(mailbox int64, uids []uint32) ([]int64, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	var out []int64
	err := s.r.query("SELECT id FROM messages WHERE mailbox = ? AND uid IN ("+placeholders(len(uids))+")",
		append([]any{mailbox}, anys(uids)...), func(st *sqlite3.Stmt) { out = append(out, st.ColumnInt64(0)) })
	return out, err
}

// SetFlags gives messages of a mailbox, by UID, the flags they have on the
// server, but for those an op waiting to be made changes.
func (s *Store) SetFlags(account string, mailbox int64, flags map[uint32]Flags) error {
	if len(flags) == 0 {
		return nil
	}
	changed := 0
	err := s.tx(func(c *conn) error {
		pending := map[uint32]Flags{}
		err := c.queryLocked("SELECT m.uid, o.flag FROM ops o JOIN messages m ON m.id = o.message WHERE m.mailbox = ? AND o.kind = ?",
			[]any{mailbox, int(OpFlag)}, func(st *sqlite3.Stmt) { pending[uint32(st.ColumnInt64(0))] |= Flags(st.ColumnInt64(1)) })
		if err != nil {
			return err
		}
		for uid, f := range flags {
			if mask := pending[uid]; mask != 0 {
				if err := c.exec("UPDATE messages SET flags = (? & ~?) | (flags & ?) WHERE mailbox = ? AND uid = ?", int64(f), int64(mask), int64(mask), mailbox, uid); err != nil {
					return err
				}
				changed += int(c.db.Changes())
				continue
			}
			if err := c.exec("UPDATE messages SET flags = ? WHERE mailbox = ? AND uid = ? AND flags != ?", int64(f), mailbox, uid, int64(f)); err != nil {
				return err
			}
			changed += int(c.db.Changes())
		}
		return nil
	})
	if err == nil && changed > 0 {
		s.changed(Change{Account: account, Mailboxes: []int64{mailbox}})
	}
	return err
}

// RemoveUIDs removes messages from a mailbox, as the server expunged them.
func (s *Store) RemoveUIDs(account string, mailbox int64, uids []uint32) error {
	if len(uids) == 0 {
		return nil
	}
	err := s.tx(func(c *conn) error {
		for _, uid := range uids {
			if err := c.exec("DELETE FROM messages WHERE mailbox = ? AND uid = ?", mailbox, uid); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.changed(Change{Account: account, Mailboxes: []int64{mailbox}})
	}
	return err
}

// Inline is a part an HTML body refers to by its Content-ID.
type Inline struct {
	CID, Type string
	Data      []byte
}

// Body is a message's text, as fetched.
type Body struct {
	Text, HTML string
	Calendar   string // iCalendar, of an invitation or a reply to one
}

// SaveBody keeps the text of a message and the images its HTML shows, and
// indexes its words. snippet replaces the one the list shows.
func (s *Store) SaveBody(account string, id int64, b Body, inline []Inline, snippet, words string) error {
	var mailbox int64
	err := s.tx(func(c *conn) error {
		var m Message
		var rcpt string
		found := false
		err := c.queryLocked("SELECT mailbox, subject, from_name, from_addr, recipients FROM messages WHERE id = ?", []any{id}, func(st *sqlite3.Stmt) {
			mailbox, found = st.ColumnInt64(0), true
			m.Subject, m.From.Name, m.From.Addr, rcpt = st.ColumnText(1), st.ColumnText(2), st.ColumnText(3), st.ColumnText(4)
		})
		if err != nil || !found {
			// A message the sync removed while its body was fetched.
			return err
		}
		if err := c.exec("INSERT OR REPLACE INTO bodies VALUES (?, ?, ?, ?)", id, b.Text, b.HTML, b.Calendar); err != nil {
			return err
		}
		for _, p := range inline {
			if err := c.exec("INSERT OR REPLACE INTO inline_parts VALUES (?, ?, ?, ?)", id, p.CID, p.Type, p.Data); err != nil {
				return err
			}
		}
		if err := c.exec("UPDATE messages SET has_body = 1, snippet = ? WHERE id = ?", snippet, id); err != nil {
			return err
		}
		json.Unmarshal([]byte(rcpt), &m.Recipients)
		if err := c.exec("DELETE FROM search WHERE rowid = ?", id); err != nil {
			return err
		}
		return c.index(id, &m, words)
	})
	if err == nil && mailbox != 0 {
		s.changed(Change{Account: account, Mailboxes: []int64{mailbox}})
	}
	return err
}

// Body returns a message's text, false when it has not been fetched.
func (s *Store) Body(id int64) (Body, bool, error) {
	var b Body
	ok := false
	err := s.r.query("SELECT text, html, calendar FROM bodies WHERE message = ?", []any{id}, func(st *sqlite3.Stmt) {
		b.Text, b.HTML, b.Calendar, ok = st.ColumnText(0), st.ColumnText(1), st.ColumnText(2), true
	})
	return b, ok, err
}

// InlinePart returns the type and the bytes of a part a message's HTML
// refers to by its Content-ID.
func (s *Store) InlinePart(id int64, cid string) (string, []byte, bool) {
	var typ string
	var data []byte
	ok := false
	s.r.query("SELECT type, data FROM inline_parts WHERE message = ? AND cid = ?", []any{id, cid}, func(st *sqlite3.Stmt) {
		typ, data, ok = st.ColumnText(0), st.ColumnBlob(1, nil), true
	})
	return typ, data, ok
}

const messageColumns = "id, account, mailbox, uid, message_id, thread, date, subject, from_name, from_addr, recipients, " +
	"in_reply_to, refs, flags, size, structure, snippet, has_body, list_unsubscribe, kind, remote, one_click"

func scanMessage(st *sqlite3.Stmt) Message {
	m := Message{
		ID: st.ColumnInt64(0), Account: st.ColumnText(1), Mailbox: st.ColumnInt64(2), UID: uint32(st.ColumnInt64(3)),
		MessageID: st.ColumnText(4), Thread: st.ColumnInt64(5), Date: time.Unix(st.ColumnInt64(6), 0),
		Subject: st.ColumnText(7), From: Address{st.ColumnText(8), st.ColumnText(9)},
		InReplyTo: st.ColumnText(11), References: strings.Fields(st.ColumnText(12)), Flags: Flags(st.ColumnInt64(13)),
		Size: uint32(st.ColumnInt64(14)), Snippet: st.ColumnText(16), HasBody: st.ColumnBool(17), ListUnsubscribe: st.ColumnText(18), Kind: Kind(st.ColumnInt(19)), Remote: st.ColumnText(20),
		OneClick: st.ColumnBool(21),
	}
	json.Unmarshal(st.ColumnRawText(10), &m.Recipients)
	json.Unmarshal(st.ColumnRawText(15), &m.Structure)
	return m
}

// Keys a backend adds to a message's References to thread it as its
// server does. They are not Message-IDs: headers Fumi writes leave them out.
const (
	GmailThread       = "gmail-thread:"
	GraphConversation = "graph-conversation:"
)

// MessageIDs returns refs without the servers' thread keys.
func MessageIDs(refs []string) []string {
	return slices.DeleteFunc(slices.Clone(refs), func(id string) bool {
		return strings.HasPrefix(id, GmailThread) || strings.HasPrefix(id, GraphConversation)
	})
}

// Reference returns the last reference starting with prefix of an
// account's message with a Message-ID, or "" when there is none.
func (s *Store) Reference(account, messageID, prefix string) (string, error) {
	var refs string
	err := s.r.query(`SELECT refs FROM messages WHERE thread = (SELECT thread FROM thread_ids WHERE account = ? AND message_id = ?)
		AND account = ? AND message_id = ? LIMIT 1`, []any{account, messageID, account, messageID},
		func(st *sqlite3.Stmt) { refs = st.ColumnText(0) })
	ids := strings.Fields(refs)
	for _, id := range slices.Backward(ids) {
		if strings.HasPrefix(id, prefix) {
			return id, err
		}
	}
	return "", err
}

// Message returns a message by its ID.
func (s *Store) Message(id int64) (Message, bool, error) {
	var m Message
	ok := false
	err := s.r.query("SELECT "+messageColumns+" FROM messages WHERE id = ?", []any{id}, func(st *sqlite3.Stmt) { m, ok = scanMessage(st), true })
	return m, ok, err
}

// WithoutSnippets returns the messages of a mailbox with neither a body
// nor a snippet, newest first.
func (s *Store) WithoutSnippets(mailbox int64, limit int) ([]Message, error) {
	var msgs []Message
	err := s.r.query("SELECT "+messageColumns+" FROM messages WHERE mailbox = ? AND has_body = 0 AND snippet = '' ORDER BY date DESC LIMIT ?",
		[]any{mailbox, limit}, func(st *sqlite3.Stmt) { msgs = append(msgs, scanMessage(st)) })
	return msgs, err
}

// SaveSnippets keeps what the list shows of messages whose bodies are not
// fetched, by message: " " for one with no text to show, which is not
// asked for again.
func (s *Store) SaveSnippets(account string, mailbox int64, snippets map[int64]string) error {
	if len(snippets) == 0 {
		return nil
	}
	err := s.tx(func(c *conn) error {
		for id, sn := range snippets {
			if err := c.exec("UPDATE messages SET snippet = ? WHERE id = ? AND has_body = 0", sn, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.changed(Change{Account: account, Mailboxes: []int64{mailbox}})
	}
	return err
}

// WithoutBodies returns the messages of a mailbox since a time whose bodies
// have not been fetched, newest first.
func (s *Store) WithoutBodies(mailbox int64, since time.Time, limit int) ([]Message, error) {
	var msgs []Message
	err := s.r.query("SELECT "+messageColumns+" FROM messages WHERE mailbox = ? AND has_body = 0 AND date >= ? ORDER BY date DESC LIMIT ?",
		[]any{mailbox, since.Unix(), limit}, func(st *sqlite3.Stmt) { msgs = append(msgs, scanMessage(st)) })
	return msgs, err
}
