package store

import (
	"time"

	"github.com/ncruces/go-sqlite3"
)

// Oldest returns the date of the earliest message the cache holds, zero
// when it holds none.
func (s *Store) Oldest() (time.Time, error) {
	var t time.Time
	err := s.r.query("SELECT coalesce(min(date), 0) FROM messages WHERE hidden = 0", nil, func(st *sqlite3.Stmt) {
		if d := st.ColumnInt64(0); d != 0 {
			t = time.Unix(d, 0)
		}
	})
	return t, err
}

// KeptBody is a message whose body the cache holds, and the bytes its
// text and inline images take.
type KeptBody struct {
	ID    int64
	Date  time.Time
	Bytes int64
}

// BodiesBefore returns the messages dated before t whose bodies the cache
// holds, the earliest first.
func (s *Store) BodiesBefore(t time.Time) ([]KeptBody, error) {
	var out []KeptBody
	err := s.r.query(`SELECT m.id, m.date, length(b.text) + length(b.html) + length(b.calendar) +
		coalesce((SELECT sum(length(i.data)) FROM inline_parts i WHERE i.message = m.id), 0)
		FROM messages m JOIN bodies b ON b.message = m.id WHERE m.date < ? ORDER BY m.date, m.id`, []any{t.Unix()}, func(st *sqlite3.Stmt) {
		out = append(out, KeptBody{ID: st.ColumnInt64(0), Date: time.Unix(st.ColumnInt64(1), 0), Bytes: st.ColumnInt64(2)})
	})
	return out, err
}

// DropBodies forgets the bodies of messages and their inline images, which
// the reader fetches again as they open. The search keeps their words.
func (s *Store) DropBodies(ids []int64) error {
	for len(ids) > 0 {
		n := min(len(ids), 500)
		batch := anys(ids[:n])
		ids = ids[n:]
		in := placeholders(len(batch))
		err := s.tx(func(c *conn) error {
			for _, q := range []string{
				"DELETE FROM bodies WHERE message IN (" + in + ")",
				"DELETE FROM inline_parts WHERE message IN (" + in + ")",
				"UPDATE messages SET has_body = 0 WHERE id IN (" + in + ")",
			} {
				if err := c.exec(q, batch...); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Compact gives the disk back the room of what was deleted. In WAL mode
// VACUUM writes the whole database into the log: the checkpoint moves it
// back and empties the log.
func (s *Store) Compact() error {
	c := s.w
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.db == nil {
		return ErrClosed
	}
	if err := c.db.Exec("VACUUM"); err != nil {
		return err
	}
	return c.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
}
