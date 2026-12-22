package store

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ncruces/go-sqlite3"
)

// Roles of special mailboxes, from their SPECIAL-USE attributes or their
// names.
const (
	RoleInbox   = "inbox"
	RoleDrafts  = "drafts"
	RoleSent    = "sent"
	RoleArchive = "archive"
	RoleJunk    = "junk"
	RoleTrash   = "trash"
	RoleAll     = "all"
	RoleFlagged = "flagged"
)

// Mailbox is a folder of an account.
type Mailbox struct {
	ID          int64
	Account     string
	Name        string // the server's, with its delimiter
	Delim       string
	Role        string
	NoSelect    bool // a folder that holds only other folders
	UIDValidity uint32
	UIDNext     uint32
	ModSeq      uint64
	// Remote is the server's ID of the mailbox, for the backends that name
	// mailboxes by IDs: a Gmail label, a Graph folder.
	Remote string
	// Cursor is where the mailbox's sync got to, for those backends: a
	// Graph delta link, Gmail's history ID.
	Cursor  string
	Unread  int // computed by Mailboxes
	Threads int // computed by Mailboxes
}

// Leaf is the mailbox's own name, after its parents'.
func (m Mailbox) Leaf() string {
	if m.Delim == "" {
		return m.Name
	}
	return m.Name[strings.LastIndex(m.Name, m.Delim)+len(m.Delim):]
}

// Depth counts the mailbox's parents.
func (m Mailbox) Depth() int {
	if m.Delim == "" {
		return 0
	}
	return strings.Count(m.Name, m.Delim)
}

// SetMailboxes makes an account's mailboxes those the server listed,
// keeping the state of those it had, and returns them with their IDs.
func (s *Store) SetMailboxes(account string, list []Mailbox) ([]Mailbox, error) {
	err := s.tx(func(c *conn) error {
		keep := map[string]bool{}
		for i := range list {
			m := &list[i]
			keep[m.Name] = true
			if m.Remote != "" {
				// A mailbox renamed on the server keeps its ID, so its
				// messages and the ops on them stay.
				if err := c.exec("UPDATE OR IGNORE mailboxes SET name = ? WHERE account = ? AND remote = ? AND name != ?", m.Name, account, m.Remote, m.Name); err != nil {
					return err
				}
			}
			attrs := ""
			if m.NoSelect {
				attrs = "noselect"
			}
			if err := c.exec("INSERT INTO mailboxes (account, name, delim, role, attrs, remote) VALUES (?, ?, ?, ?, ?, ?) "+
				"ON CONFLICT (account, name) DO UPDATE SET delim = excluded.delim, role = excluded.role, attrs = excluded.attrs, remote = excluded.remote",
				account, m.Name, m.Delim, m.Role, attrs, m.Remote); err != nil {
				return err
			}
		}
		var gone []int64
		err := c.queryLocked("SELECT id, name FROM mailboxes WHERE account = ?", []any{account}, func(st *sqlite3.Stmt) {
			if !keep[st.ColumnText(1)] {
				gone = append(gone, st.ColumnInt64(0))
			}
		})
		if err != nil {
			return err
		}
		for _, id := range gone {
			if err := c.exec("DELETE FROM mailboxes WHERE id = ?", id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.changed(Change{Account: account})
	return s.Mailboxes(account)
}

// Mailboxes returns an account's mailboxes, with the count of their unread
// messages.
func (s *Store) Mailboxes(account string) ([]Mailbox, error) {
	var list []Mailbox
	err := s.r.query(`SELECT m.id, m.account, m.name, m.delim, m.role, m.attrs, m.uidvalidity, m.uidnext, m.modseq, m.remote, m.cursor,
		(SELECT count(*) FROM messages WHERE mailbox = m.id AND flags & 1 = 0 AND hidden = 0 AND flags & 16 = 0),
		(SELECT count(*) FROM mailbox_threads WHERE mailbox = m.id)
		FROM mailboxes m WHERE m.account = ? ORDER BY m.name`, []any{account}, func(st *sqlite3.Stmt) {
		list = append(list, Mailbox{
			ID: st.ColumnInt64(0), Account: st.ColumnText(1), Name: st.ColumnText(2), Delim: st.ColumnText(3),
			Role: st.ColumnText(4), NoSelect: st.ColumnText(5) == "noselect", UIDValidity: uint32(st.ColumnInt64(6)),
			UIDNext: uint32(st.ColumnInt64(7)), ModSeq: uint64(st.ColumnInt64(8)), Remote: st.ColumnText(9), Cursor: st.ColumnText(10),
			Unread: st.ColumnInt(11), Threads: st.ColumnInt(12),
		})
	})
	return list, err
}

// RenameMailbox renames a mailbox of the cache and the mailboxes inside
// it, as the server did, so that their messages stay.
func (s *Store) RenameMailbox(account, old, name string) error {
	var delim string
	err := s.tx(func(c *conn) error {
		if err := c.queryLocked("SELECT delim FROM mailboxes WHERE account = ? AND name = ?", []any{account, old},
			func(st *sqlite3.Stmt) { delim = st.ColumnText(0) }); err != nil {
			return err
		}
		if err := c.exec("UPDATE mailboxes SET name = ? WHERE account = ? AND name = ?", name, account, old); err != nil {
			return err
		}
		if delim == "" {
			return nil
		}
		// SQLite's substr counts characters.
		prefix := old + delim
		n := utf8.RuneCountInString(prefix)
		return c.exec("UPDATE mailboxes SET name = ? || substr(name, ?) WHERE account = ? AND substr(name, 1, ?) = ?",
			name+delim, n+1, account, n, prefix)
	})
	if err == nil {
		s.changed(Change{Account: account})
	}
	return err
}

// Inside returns the mailboxes inside a mailbox of an account, at any
// depth, the deepest first.
func Inside(boxes []Mailbox, b Mailbox) []Mailbox {
	var out []Mailbox
	if b.Delim == "" {
		return nil
	}
	for _, x := range boxes {
		if strings.HasPrefix(x.Name, b.Name+b.Delim) {
			out = append(out, x)
		}
	}
	slices.SortFunc(out, func(x, y Mailbox) int { return y.Depth() - x.Depth() })
	return out
}

// SetMailboxState keeps where a mailbox's sync got to.
func (s *Store) SetMailboxState(id int64, uidValidity, uidNext uint32, modSeq uint64) error {
	return s.tx(func(c *conn) error {
		return c.exec("UPDATE mailboxes SET uidvalidity = ?, uidnext = ?, modseq = ? WHERE id = ?", uidValidity, uidNext, modSeq, id)
	})
}

// SetCursor keeps where the sync of a mailbox of an API backend got to.
func (s *Store) SetCursor(id int64, cursor string) error {
	return s.tx(func(c *conn) error { return c.exec("UPDATE mailboxes SET cursor = ? WHERE id = ?", cursor, id) })
}

// ResetMailbox forgets a mailbox's messages, whose UIDs the server renumbered.
func (s *Store) ResetMailbox(account string, id int64) error {
	err := s.tx(func(c *conn) error {
		if err := c.exec("DELETE FROM messages WHERE mailbox = ?", id); err != nil {
			return err
		}
		return c.exec("UPDATE mailboxes SET uidvalidity = 0, uidnext = 0, modseq = 0, cursor = '' WHERE id = ?", id)
	})
	if err == nil {
		s.changed(Change{Account: account, Mailboxes: []int64{id}})
	}
	return err
}

// RemoveAccount forgets everything of an account.
func (s *Store) RemoveAccount(account string) error {
	err := s.tx(func(c *conn) error {
		if err := c.exec("DELETE FROM mailboxes WHERE account = ?", account); err != nil {
			return err
		}
		if err := c.exec("DELETE FROM thread_ids WHERE account = ?", account); err != nil {
			return err
		}
		if err := c.exec("DELETE FROM remote_drafts WHERE account = ?", account); err != nil {
			return err
		}
		return c.exec("DELETE FROM correspondents WHERE account = ?", account)
	})
	if err == nil {
		s.changed(Change{Account: account})
	}
	return err
}
