package store

import (
	"encoding/json"

	"github.com/ncruces/go-sqlite3"

	"github.com/Bush2021/fumi/internal/mailmime"
)

// Functions for the backends that name messages by IDs (Remote) rather
// than by UIDs: the Gmail API and Microsoft Graph.

// Remotes returns the server IDs of a mailbox's messages, with their flags.
func (s *Store) Remotes(mailbox int64) (map[string]Flags, error) {
	out := map[string]Flags{}
	err := s.r.query("SELECT remote, flags FROM messages WHERE mailbox = ? AND remote != ''", []any{mailbox},
		func(st *sqlite3.Stmt) { out[st.ColumnText(0)] = Flags(st.ColumnInt64(1)) })
	return out, err
}

// SetRemoteFlags gives every copy of messages of an account, by server ID,
// the flags they have on the server, but for those an op waiting to be made
// changes.
func (s *Store) SetRemoteFlags(account string, flags map[string]Flags) error {
	if len(flags) == 0 {
		return nil
	}
	changed := 0
	err := s.tx(func(c *conn) error {
		for remote, f := range flags {
			var mask Flags
			err := c.queryLocked("SELECT o.flag FROM ops o JOIN messages m ON m.id = o.message WHERE m.account = ? AND m.remote = ? AND o.kind = ?",
				[]any{account, remote, int(OpFlag)}, func(st *sqlite3.Stmt) { mask |= Flags(st.ColumnInt64(0)) })
			if err != nil {
				return err
			}
			if err := c.exec("UPDATE messages SET flags = (? & ~?) | (flags & ?) WHERE account = ? AND remote = ? AND flags != ((? & ~?) | (flags & ?))",
				int64(f), int64(mask), int64(mask), account, remote, int64(f), int64(mask), int64(mask)); err != nil {
				return err
			}
			changed += int(c.db.Changes())
		}
		return nil
	})
	if err == nil && changed > 0 {
		s.changed(Change{Account: account})
	}
	return err
}

// RemoveRemotes removes messages from a mailbox by server ID, or from every
// mailbox of the account with mailbox 0.
func (s *Store) RemoveRemotes(account string, mailbox int64, remotes []string) error {
	if len(remotes) == 0 {
		return nil
	}
	err := s.tx(func(c *conn) error {
		for _, r := range remotes {
			var err error
			if mailbox == 0 {
				err = c.exec("DELETE FROM messages WHERE account = ? AND remote = ?", account, r)
			} else {
				err = c.exec("DELETE FROM messages WHERE mailbox = ? AND remote = ?", mailbox, r)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.changed(Change{Account: account})
	}
	return err
}

// ByRemote returns the copies of a message of an account by its server ID,
// one per mailbox it is in.
func (s *Store) ByRemote(account, remote string) ([]Message, error) {
	var out []Message
	err := s.r.query("SELECT "+messageColumns+" FROM messages WHERE account = ? AND remote = ?", []any{account, remote},
		func(st *sqlite3.Stmt) { out = append(out, scanMessage(st)) })
	return out, err
}

// SetUnsubscribe keeps how every copy of a message lets its reader leave
// its list, read from the message itself by a backend whose sync does not
// tell it.
func (s *Store) SetUnsubscribe(account, remote, field string, oneClick bool) error {
	return s.tx(func(c *conn) error {
		return c.exec("UPDATE messages SET list_unsubscribe = ?, one_click = ? WHERE account = ? AND remote = ?",
			field, oneClick, account, remote)
	})
}

// SetStructure keeps the structure of every copy of a message, read from
// the message itself by a backend whose sync does not tell it.
func (s *Store) SetStructure(account, remote string, st mailmime.Structure) error {
	b, _ := json.Marshal(st)
	return s.tx(func(c *conn) error {
		return c.exec("UPDATE messages SET structure = ?, attachments = ? WHERE account = ? AND remote = ?",
			string(b), len(st.Attachments) > 0, account, remote)
	})
}

// RemoteDraft returns the server's ID of a draft Fumi saved there, by the
// draft's Message-ID, or "" when it saved none.
func (s *Store) RemoteDraft(account, messageID string) (string, error) {
	var id string
	err := s.r.query("SELECT draft FROM remote_drafts WHERE account = ? AND message_id = ?", []any{account, messageID},
		func(st *sqlite3.Stmt) { id = st.ColumnText(0) })
	return id, err
}

// SetRemoteDraft keeps the server's ID of a draft Fumi saved there, and
// that of the message it holds now, whose copies in the cache get the
// draft's Message-ID in place of the server's.
func (s *Store) SetRemoteDraft(account, messageID, draft, remote string) error {
	err := s.tx(func(c *conn) error {
		if err := c.exec("INSERT OR REPLACE INTO remote_drafts VALUES (?, ?, ?, ?)", account, messageID, draft, remote); err != nil {
			return err
		}
		return c.exec("UPDATE messages SET message_id = ? WHERE account = ? AND remote = ?", messageID, account, remote)
	})
	if err == nil {
		s.changed(Change{Account: account})
	}
	return err
}

// ForgetRemoteDraft forgets a draft deleted from the server.
func (s *Store) ForgetRemoteDraft(account, messageID string) error {
	return s.tx(func(c *conn) error {
		return c.exec("DELETE FROM remote_drafts WHERE account = ? AND message_id = ?", account, messageID)
	})
}
