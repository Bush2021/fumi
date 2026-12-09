package store

import (
	"time"

	"github.com/ncruces/go-sqlite3"
)

// Match is a message a rule's search found.
type Match struct {
	ID      int64
	Account string
	Flags   Flags
}

// InboxMatches returns the messages of the inbox of account, or of every
// account's when it is "", that e finds, of those the cache added after
// the message after and dated after since.
func (s *Store) InboxMatches(account string, after int64, since time.Time, e Expr) ([]Match, error) {
	cond, args, ok := e.where(compiling{now: time.Now()})
	if !ok {
		return nil, nil
	}
	where := "x.role = 'inbox' AND " + visible + " AND m.id > ? AND m.date > ? AND " + cond
	args = append([]any{after, since.Unix()}, args...)
	if account != "" {
		where += " AND m.account = ?"
		args = append(args, account)
	}
	var out []Match
	err := s.r.query("SELECT m.id, m.account, m.flags FROM messages m JOIN mailboxes x ON x.id = m.mailbox WHERE "+where+" ORDER BY m.id", args,
		func(st *sqlite3.Stmt) {
			out = append(out, Match{st.ColumnInt64(0), st.ColumnText(1), Flags(st.ColumnInt64(2))})
		})
	return out, err
}
