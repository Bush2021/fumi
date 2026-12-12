package store

import (
	"time"

	"github.com/ncruces/go-sqlite3"
)

// OpKind is what an operation does to a message on its server.
type OpKind int

const (
	// OpFlag sets or clears a flag.
	OpFlag OpKind = iota
	// OpMove moves the message to another mailbox.
	OpMove
	// OpExpunge deletes the message for good. Only the trash's are.
	OpExpunge
)

// Op is a change the user made to a message, which the cache shows at once
// and the account's engine makes on the server when it is due.
type Op struct {
	ID      int64
	Message int64
	Kind    OpKind
	Flag    Flags // OpFlag's
	Set     bool  // OpFlag sets Flag, rather than clearing it
	Dest    int64 // OpMove's mailbox
	Due     time.Time

	// Where the message is, filled by DueOps.
	Mailbox int64
	UID     uint32
	Remote  string
}

// visible are the messages a view shows: neither on their way out of
// their mailbox nor marked deleted by a client that leaves them there.
const visible = "m.hidden = 0 AND m.flags & 16 = 0"

// Enqueue makes ops in the cache and keeps them for the engine of account.
// A flag op replaces the pending one of the same message and flag; a move
// or an expunge hides the message at once. It returns the ops' IDs.
func (s *Store) Enqueue(account string, ops []Op) ([]int64, error) {
	var ids []int64
	var boxes []int64
	err := s.tx(func(c *conn) error {
		for _, op := range ops {
			var mailbox int64
			if err := c.queryLocked("SELECT mailbox FROM messages WHERE id = ?", []any{op.Message}, func(st *sqlite3.Stmt) { mailbox = st.ColumnInt64(0) }); err != nil {
				return err
			}
			if mailbox == 0 {
				continue
			}
			boxes = append(boxes, mailbox)
			switch op.Kind {
			case OpFlag:
				if err := c.exec("DELETE FROM ops WHERE message = ? AND kind = ? AND flag = ?", op.Message, int(OpFlag), int64(op.Flag)); err != nil {
					return err
				}
				q := "UPDATE messages SET flags = flags | ? WHERE id = ?"
				if !op.Set {
					q = "UPDATE messages SET flags = flags & ~? WHERE id = ?"
				}
				if err := c.exec(q, int64(op.Flag), op.Message); err != nil {
					return err
				}
			default:
				if err := c.exec("UPDATE messages SET hidden = 1 WHERE id = ?", op.Message); err != nil {
					return err
				}
			}
			if err := c.exec("INSERT INTO ops (account, message, kind, flag, set_, dest, due) VALUES (?, ?, ?, ?, ?, ?, ?)",
				account, op.Message, int(op.Kind), int64(op.Flag), op.Set, op.Dest, op.Due.UnixMilli()); err != nil {
				return err
			}
			ids = append(ids, c.db.LastInsertRowID())
		}
		return nil
	})
	if err == nil && len(ids) > 0 {
		s.changed(Change{Account: account, Mailboxes: boxes})
	}
	return ids, err
}

// Undo takes back moves and expunges the engine has not made yet, showing
// their messages again. It returns how many it took back.
func (s *Store) Undo(account string, ids []int64) (int, error) {
	n := 0
	err := s.tx(func(c *conn) error {
		for _, id := range ids {
			if err := c.exec("UPDATE messages SET hidden = 0 WHERE id = (SELECT message FROM ops WHERE id = ? AND kind != ?)", id, int(OpFlag)); err != nil {
				return err
			}
			if err := c.exec("DELETE FROM ops WHERE id = ?", id); err != nil {
				return err
			}
			n += int(c.db.Changes())
		}
		return nil
	})
	if err == nil && n > 0 {
		s.changed(Change{Account: account})
	}
	return n, err
}

// DueOps returns the ops of account due by now, with where their messages
// are, by mailbox and in the order they were made.
func (s *Store) DueOps(account string, now time.Time) ([]Op, error) {
	var ops []Op
	err := s.r.query(`SELECT o.id, o.message, o.kind, o.flag, o.set_, o.dest, o.due, m.mailbox, m.uid, m.remote
		FROM ops o JOIN messages m ON m.id = o.message WHERE o.account = ? AND o.due <= ? ORDER BY m.mailbox, o.id`,
		[]any{account, now.UnixMilli()}, func(st *sqlite3.Stmt) {
			ops = append(ops, Op{
				ID: st.ColumnInt64(0), Message: st.ColumnInt64(1), Kind: OpKind(st.ColumnInt(2)), Flag: Flags(st.ColumnInt64(3)),
				Set: st.ColumnBool(4), Dest: st.ColumnInt64(5), Due: time.UnixMilli(st.ColumnInt64(6)),
				Mailbox: st.ColumnInt64(7), UID: uint32(st.ColumnInt64(8)), Remote: st.ColumnText(9),
			})
		})
	return ops, err
}

// NextOp returns when the next op of account is due, false when none waits.
func (s *Store) NextOp(account string) (time.Time, bool) {
	var due time.Time
	ok := false
	s.r.query("SELECT min(due) FROM ops WHERE account = ?", []any{account}, func(st *sqlite3.Stmt) {
		if st.ColumnType(0) != sqlite3.NULL {
			due, ok = time.UnixMilli(st.ColumnInt64(0)), true
		}
	})
	return due, ok
}

// FinishOps forgets ops the engine made, or the server refused. A move or
// an expunge made takes its message out of the cache; one refused shows it
// again. A refused flag goes back as the server keeps it, unless the user
// changed it again meanwhile, and the next sync of an IMAP mailbox reads
// all of its flags again.
func (s *Store) FinishOps(account string, ops []Op, made bool) error {
	boxes := map[int64]bool{}
	err := s.tx(func(c *conn) error {
		for _, op := range ops {
			boxes[op.Mailbox] = true
			// An op replaced while it was made is the user's change since.
			replaced := true
			if err := c.queryLocked("SELECT 1 FROM ops WHERE id = ?", []any{op.ID}, func(*sqlite3.Stmt) { replaced = false }); err != nil {
				return err
			}
			if err := c.exec("DELETE FROM ops WHERE id = ?", op.ID); err != nil {
				return err
			}
			var err error
			switch {
			case op.Kind == OpFlag && !made:
				if !replaced {
					q := "UPDATE messages SET flags = flags & ~? WHERE id = ?"
					if !op.Set {
						q = "UPDATE messages SET flags = flags | ? WHERE id = ?"
					}
					if err := c.exec(q, int64(op.Flag), op.Message); err != nil {
						return err
					}
				}
				err = c.exec("UPDATE mailboxes SET modseq = 0 WHERE id = ?", op.Mailbox)
			case op.Kind == OpFlag:
			case made:
				err = c.exec("DELETE FROM messages WHERE id = ?", op.Message)
			default:
				err = c.exec("UPDATE messages SET hidden = 0 WHERE id = ?", op.Message)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && len(ops) > 0 {
		ids := make([]int64, 0, len(boxes))
		for id := range boxes {
			ids = append(ids, id)
		}
		s.changed(Change{Account: account, Mailboxes: ids})
	}
	return err
}

// Target is a message an action on its thread may act on.
type Target struct {
	ID      int64
	Thread  int64
	Mailbox int64
	Role    string // its mailbox's
	Flags   Flags
	Date    time.Time
	// MessageID is the message's Message-ID, which its copies in other
	// mailboxes share.
	MessageID string
}

// FromSenders returns, by account, the messages after the message ID after
// whose sender is one of addrs (lower case), outside the trash, the junk,
// Sent and Drafts.
func (s *Store) FromSenders(after int64, addrs []string) (map[string][]int64, error) {
	out := map[string][]int64{}
	if len(addrs) == 0 {
		return out, nil
	}
	err := s.r.query("SELECT m.id, m.account FROM messages m JOIN mailboxes x ON x.id = m.mailbox WHERE m.id > ? AND "+visible+
		" AND x.role NOT IN ('trash', 'junk', 'sent', 'drafts') AND lower(m.from_addr) IN ("+placeholders(len(addrs))+")",
		append([]any{after}, anys(addrs)...), func(st *sqlite3.Stmt) {
			account := st.ColumnText(1)
			out[account] = append(out[account], st.ColumnInt64(0))
		})
	return out, err
}

// Targets returns the messages of threads that a view shows: those in
// mailbox, or with mailbox 0, as for a search, those of every mailbox of
// account but the trash and the junk. They come the earliest first.
func (s *Store) Targets(account string, mailbox int64, threads []int64) ([]Target, error) {
	scope := "m.mailbox = ?"
	args := []any{mailbox}
	if mailbox == 0 {
		scope = "x.account = ? AND x.role NOT IN ('trash', 'junk')"
		args = []any{account}
	}
	args = append(args, anys(threads)...)
	var out []Target
	err := s.r.query("SELECT "+targetColumns+" FROM messages m JOIN mailboxes x ON x.id = m.mailbox WHERE "+
		scope+" AND "+visible+" AND m.thread IN ("+placeholders(len(threads))+") ORDER BY m.date, m.id", args, func(st *sqlite3.Stmt) {
		out = append(out, targetOf(st))
	})
	return out, err
}

// WithMessageIDs returns the messages of a mailbox of some Message-IDs.
func (s *Store) WithMessageIDs(mailbox int64, ids []string) ([]Target, error) {
	var out []Target
	if len(ids) == 0 {
		return out, nil
	}
	err := s.r.query("SELECT "+targetColumns+" FROM messages m JOIN mailboxes x ON x.id = m.mailbox WHERE m.mailbox = ? AND "+visible+
		" AND m.message_id IN ("+placeholders(len(ids))+") ORDER BY m.date, m.id", append([]any{mailbox}, anys(ids)...), func(st *sqlite3.Stmt) {
		out = append(out, targetOf(st))
	})
	return out, err
}

const targetColumns = "m.id, m.thread, m.mailbox, x.role, m.flags, m.date, m.message_id"

func targetOf(st *sqlite3.Stmt) Target {
	return Target{ID: st.ColumnInt64(0), Thread: st.ColumnInt64(1), Mailbox: st.ColumnInt64(2), Role: st.ColumnText(3),
		Flags: Flags(st.ColumnInt64(4)), Date: time.Unix(st.ColumnInt64(5), 0), MessageID: st.ColumnText(6)}
}
