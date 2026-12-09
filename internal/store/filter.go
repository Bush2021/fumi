package store

import (
	"fmt"
	"strings"

	"github.com/ncruces/go-sqlite3"
)

// ListFilter narrows a list of threads to some of them.
type ListFilter int

const (
	FilterNone ListFilter = iota
	FilterUnread
	FilterStarred
	FilterAttachments
)

// Filtered returns those of threads, in their order, with a message f
// asks for: one of mailboxes, or with none, as for a search, one of
// account's mailboxes ("" for every account's) but the trash and the
// junk. A star or an attachment counts in the sent mail of the
// mailboxes' accounts too, as the rows show them.
func (s *Store) Filtered(account string, mailboxes []int64, threads []int64, f ListFilter) ([]int64, error) {
	if f == FilterNone || len(threads) == 0 {
		return threads, nil
	}
	var scope string
	var args []any
	switch {
	case len(mailboxes) > 0 && f != FilterUnread:
		in := placeholders(len(mailboxes))
		scope = "(m.mailbox IN (" + in + ") OR (x.role = 'sent' AND x.account IN (SELECT account FROM mailboxes WHERE id IN (" + in + "))))"
		args = append(anys(mailboxes), anys(mailboxes)...)
	case len(mailboxes) > 0:
		scope = "m.mailbox IN (" + placeholders(len(mailboxes)) + ")"
		args = anys(mailboxes)
	case account != "":
		scope = "x.account = ? AND x.role NOT IN ('trash', 'junk')"
		args = []any{account}
	default:
		scope = "x.role NOT IN ('trash', 'junk')"
	}
	var cond string
	switch f {
	case FilterUnread:
		cond = fmt.Sprintf("m.flags & %d = 0", Seen)
	case FilterStarred:
		cond = fmt.Sprintf("m.flags & %d != 0", Flagged)
	case FilterAttachments:
		cond = "m.attachments != 0"
	}
	has := map[int64]bool{}
	err := s.r.query("SELECT DISTINCT m.thread FROM messages m JOIN mailboxes x ON x.id = m.mailbox WHERE "+
		strings.Join([]string{scope, visible, cond}, " AND "), args, func(st *sqlite3.Stmt) {
		has[st.ColumnInt64(0)] = true
	})
	out := make([]int64, 0, len(threads))
	for _, t := range threads {
		if has[t] {
			out = append(out, t)
		}
	}
	return out, err
}
