package store

import (
	"github.com/ncruces/go-sqlite3"
)

// Replies finds the thread and the mailbox of account's message with
// messageID, a sent one's first, 0 when the cache has none, and the
// senders of the messages after it in its thread or that answer it.
func (s *Store) Replies(account, messageID string) (thread, mailbox int64, from []string, err error) {
	var date int64
	err = s.r.query("SELECT m.thread, m.mailbox, m.date FROM messages m JOIN mailboxes x ON x.id = m.mailbox WHERE m.account = ? AND m.message_id = ? AND "+visible+
		" ORDER BY x.role = 'sent' DESC LIMIT 1", []any{account, messageID}, func(st *sqlite3.Stmt) {
		thread, mailbox, date = st.ColumnInt64(0), st.ColumnInt64(1), st.ColumnInt64(2)
	})
	if err != nil {
		return 0, 0, nil, err
	}
	err = s.r.query("SELECT m.from_addr FROM messages m WHERE m.account = ? AND m.message_id != ? AND "+visible+
		" AND ((m.thread = ? AND m.date > ?) OR instr(m.in_reply_to, ?) > 0 OR instr(m.refs, ?) > 0)",
		[]any{account, messageID, thread, date, messageID, messageID}, func(st *sqlite3.Stmt) {
			from = append(from, st.ColumnText(0))
		})
	return thread, mailbox, from, err
}
