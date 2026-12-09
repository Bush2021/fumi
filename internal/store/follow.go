package store

import (
	"encoding/json"
	"time"

	"github.com/ncruces/go-sqlite3"
)

// Follower is a message of a thread known by Message-IDs.
type Follower struct {
	ID         int64
	Role       string // its mailbox's
	Recipients Recipients
}

// Following returns account's messages the cache added after the message
// after and dated after since, but those of the trash, the junk, Sent and
// Drafts, that belong to the thread of the messages of ids: one of them,
// one answering one, or one the cache threads with them.
func (s *Store) Following(account string, after int64, since time.Time, ids []string) ([]Follower, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	b, _ := json.Marshal(ids)
	list := string(b)
	var out []Follower
	err := s.r.query("SELECT m.id, x.role, m.recipients FROM messages m JOIN mailboxes x ON x.id = m.mailbox WHERE m.account = ? AND m.id > ? AND m.date > ? AND "+visible+
		" AND x.role NOT IN ('trash', 'junk', 'sent', 'drafts') AND (m.message_id IN (SELECT value FROM json_each(?))"+
		" OR m.in_reply_to IN (SELECT value FROM json_each(?)) OR EXISTS (SELECT 1 FROM json_each(?) j WHERE instr(m.refs, j.value) > 0)"+
		" OR m.thread IN (SELECT thread FROM messages WHERE account = ? AND message_id IN (SELECT value FROM json_each(?))))",
		[]any{account, after, since.Unix(), list, list, list, account, list}, func(st *sqlite3.Stmt) {
			f := Follower{ID: st.ColumnInt64(0), Role: st.ColumnText(1)}
			json.Unmarshal([]byte(st.ColumnText(2)), &f.Recipients)
			out = append(out, f)
		})
	return out, err
}
