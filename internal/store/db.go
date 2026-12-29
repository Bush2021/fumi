// Package store keeps what Fumi knows of the mail on its servers, in
// SQLite: the mailboxes, the messages' headers, the bodies fetched, and an
// index to search them. It is a cache, yet never dropped by itself: all mail
// would come from the servers again, and changes they have not heard of
// would be lost.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/ext/fts5"
)

// base is the version of schema, which never changes: a new layout is one
// more of upgrades, so that no user has to sync all mail again.
const base = 9

// version is the schema's with every upgrade made.
var version = int64(base + len(upgrades))

// upgrades make each version after base from the one before it, on new
// caches as on those kept from an earlier Fumi. One that shipped is never
// changed. Each runs in a transaction with foreign keys on: dropping a
// table others refer to deletes their rows.
//
// A column only the server can fill starts as unknown, and the sync reads
// it again for the messages that need it, not for all.
var upgrades = []string{
	// 10. The drafts Fumi put on servers that give messages IDs of their
	// own: a draft by its Message-ID, its ID there, and that of the message
	// it holds.
	`CREATE TABLE remote_drafts (
		account TEXT NOT NULL,
		message_id TEXT NOT NULL,
		draft TEXT NOT NULL,
		remote TEXT NOT NULL,
		PRIMARY KEY (account, message_id)
	) WITHOUT ROWID;`,
}

var schema = `
CREATE TABLE meta (key TEXT PRIMARY KEY, value INTEGER NOT NULL) WITHOUT ROWID;
INSERT INTO meta VALUES ('thread', 0);
CREATE TABLE mailboxes (
	id INTEGER PRIMARY KEY,
	account TEXT NOT NULL,
	name TEXT NOT NULL,
	delim TEXT NOT NULL,
	role TEXT NOT NULL,
	attrs TEXT NOT NULL,
	uidvalidity INTEGER NOT NULL DEFAULT 0,
	uidnext INTEGER NOT NULL DEFAULT 0,
	modseq INTEGER NOT NULL DEFAULT 0,
	remote TEXT NOT NULL DEFAULT '',
	cursor TEXT NOT NULL DEFAULT '',
	UNIQUE (account, name)
);
CREATE TABLE messages (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	account TEXT NOT NULL,
	mailbox INTEGER NOT NULL REFERENCES mailboxes(id) ON DELETE CASCADE,
	uid INTEGER NOT NULL,
	message_id TEXT NOT NULL,
	thread INTEGER NOT NULL,
	date INTEGER NOT NULL,
	subject TEXT NOT NULL,
	from_name TEXT NOT NULL,
	from_addr TEXT NOT NULL,
	recipients TEXT NOT NULL,
	in_reply_to TEXT NOT NULL,
	refs TEXT NOT NULL,
	flags INTEGER NOT NULL,
	size INTEGER NOT NULL,
	structure TEXT NOT NULL,
	attachments INTEGER NOT NULL,
	snippet TEXT NOT NULL DEFAULT '',
	has_body INTEGER NOT NULL DEFAULT 0,
	list_unsubscribe TEXT NOT NULL,
	one_click INTEGER NOT NULL DEFAULT 0,
	kind INTEGER NOT NULL,
	hidden INTEGER NOT NULL DEFAULT 0,
	remote TEXT NOT NULL DEFAULT '',
	UNIQUE (mailbox, uid, remote)
);
CREATE INDEX messages_by_remote ON messages (account, remote) WHERE remote != '';
CREATE INDEX messages_by_date ON messages (mailbox, date);
CREATE INDEX messages_by_thread ON messages (thread, mailbox, date);
-- The mailboxes' unread counts read only the unread messages.
CREATE INDEX messages_unread ON messages (mailbox) WHERE flags & 1 = 0 AND hidden = 0 AND flags & 16 = 0;
-- A row for each thread with visible messages in a mailbox, which the lists
-- read instead of grouping the messages: the latest one's date, sender and
-- kind, and how many are unread. The triggers below keep it.
CREATE TABLE mailbox_threads (
	mailbox INTEGER NOT NULL REFERENCES mailboxes(id) ON DELETE CASCADE,
	thread INTEGER NOT NULL,
	date INTEGER NOT NULL,
	from_addr TEXT NOT NULL,
	kind INTEGER NOT NULL,
	unread INTEGER NOT NULL,
	PRIMARY KEY (mailbox, thread)
) WITHOUT ROWID;
CREATE INDEX mailbox_threads_by_date ON mailbox_threads (mailbox, date);
CREATE TABLE thread_ids (
	account TEXT NOT NULL,
	message_id TEXT NOT NULL,
	thread INTEGER NOT NULL,
	PRIMARY KEY (account, message_id)
) WITHOUT ROWID;
CREATE INDEX thread_ids_by_thread ON thread_ids (thread);
-- The addresses the account sent mail to.
CREATE TABLE correspondents (
	account TEXT NOT NULL,
	addr TEXT NOT NULL,
	PRIMARY KEY (account, addr)
) WITHOUT ROWID;
CREATE TABLE bodies (
	message INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
	text TEXT NOT NULL,
	html TEXT NOT NULL,
	calendar TEXT NOT NULL
);
CREATE TABLE inline_parts (
	message INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	cid TEXT NOT NULL,
	type TEXT NOT NULL,
	data BLOB NOT NULL,
	PRIMARY KEY (message, cid)
) WITHOUT ROWID;
-- AUTOINCREMENT: an op replaced while the engine makes it must not hand
-- its ID to the new one, which finishing the old would then delete.
CREATE TABLE ops (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	account TEXT NOT NULL,
	message INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	kind INTEGER NOT NULL,
	flag INTEGER NOT NULL,
	set_ INTEGER NOT NULL,
	dest INTEGER NOT NULL,
	due INTEGER NOT NULL
);
CREATE INDEX ops_by_due ON ops (account, due);
CREATE INDEX ops_by_message ON ops (message);
CREATE VIRTUAL TABLE search USING fts5(subject, sender, recipient, cc, body, content='', contentless_delete=1, tokenize='unicode61 remove_diacritics 2');
CREATE TRIGGER messages_unindex AFTER DELETE ON messages BEGIN
	DELETE FROM search WHERE rowid = old.id;
END;
CREATE TRIGGER messages_summary_insert AFTER INSERT ON messages BEGIN
` + summaryAdd("new") + `
END;
CREATE TRIGGER messages_summary_delete AFTER DELETE ON messages BEGIN
` + summaryRemove("old") + `
END;
CREATE TRIGGER messages_summary_update AFTER UPDATE OF mailbox, thread, date, from_addr, kind, flags, hidden ON messages BEGIN
` + summaryRemove("old") + summaryAdd("new") + `
END;
`

// summaryAdd is what a message row r, visible, adds to its thread's row of
// mailbox_threads. Each step is an index lookup: a thread can hold
// thousands of messages, which counting again on every change would read.
func summaryAdd(r string) string {
	return `	INSERT INTO mailbox_threads (mailbox, thread, date, from_addr, kind, unread)
		SELECT ` + r + `.mailbox, ` + r + `.thread, ` + r + `.date, ` + r + `.from_addr, ` + r + `.kind, ` + r + `.flags & 1 = 0
		WHERE ` + r + `.hidden = 0 AND ` + r + `.flags & 16 = 0
		ON CONFLICT (mailbox, thread) DO UPDATE SET unread = unread + excluded.unread,
			date = iif(excluded.date >= date, excluded.date, date),
			from_addr = iif(excluded.date >= date, excluded.from_addr, from_addr),
			kind = iif(excluded.date >= date, excluded.kind, kind);
`
}

// summaryRemove takes a message row r, visible, out of its thread's row:
// the row goes with the thread's last visible message, and takes the next
// latest when r was the latest.
func summaryRemove(r string) string {
	in := `mailbox = ` + r + `.mailbox AND thread = ` + r + `.thread`
	was := r + `.hidden = 0 AND ` + r + `.flags & 16 = 0`
	return `	UPDATE mailbox_threads SET unread = unread - (` + r + `.flags & 1 = 0) WHERE ` + in + ` AND ` + was + `;
	DELETE FROM mailbox_threads WHERE ` + in + ` AND ` + was + `
		AND NOT EXISTS (SELECT 1 FROM messages WHERE ` + in + ` AND hidden = 0 AND flags & 16 = 0);
	UPDATE mailbox_threads SET (date, from_addr, kind) = (
		SELECT date, from_addr, kind FROM messages WHERE ` + in + ` AND hidden = 0 AND flags & 16 = 0 ORDER BY date DESC, id DESC LIMIT 1)
		WHERE ` + in + ` AND ` + was + ` AND date <= ` + r + `.date;
`
}

// Store is the cache. Its methods are safe from any goroutine.
type Store struct {
	w, r *conn // writes go through w; the views read through r

	// Raised says that Open made the schema newer: an earlier Fumi may
	// refuse the cache from then on.
	Raised bool

	mu        sync.Mutex
	listeners map[int]func(Change)
	next      int
}

// Change tells what a write touched: the mailboxes of an account, all of
// its mailboxes when Mailboxes is nil.
type Change struct {
	Account   string
	Mailboxes []int64
}

// What keeps a cache from opening. None of them changes it: whether to
// give a cache up is the user's to say, as it holds what the server has
// not heard of yet.
var (
	// ErrNewer is a cache a later Fumi upgraded.
	ErrNewer = errors.New("store: the cache is of a newer version of Fumi")
	// ErrOlder is a cache of an earlier schema: one OpenReadOnly finds
	// before Fumi upgraded it, or one no upgrade starts from.
	ErrOlder = errors.New("store: the cache is of an earlier version of Fumi")
	// ErrDamaged is a cache SQLite cannot read.
	ErrDamaged = errors.New("store: the cache is damaged")
)

// damaged adds ErrDamaged to SQLite's own word for it.
func damaged(err error) error {
	if errors.Is(err, sqlite3.CORRUPT) || errors.Is(err, sqlite3.NOTADB) {
		return fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	return err
}

// Open opens the cache at path, making it if there is none and upgrading
// one of an earlier schema.
func Open(path string) (*Store, error) {
	w, err := openConn(path, false)
	if err != nil {
		return nil, damaged(err)
	}
	was, err := w.version()
	if err == nil {
		err = w.prepare()
	}
	if err != nil {
		w.close()
		return nil, damaged(err)
	}
	r, err := openConn(path, true)
	if err != nil {
		w.close()
		return nil, damaged(err)
	}
	return &Store{w: w, r: r, Raised: was < version, listeners: map[int]func(Change){}}, nil
}

func (c *conn) version() (v int64, err error) {
	err = c.query("PRAGMA user_version", nil, func(s *sqlite3.Stmt) { v = s.ColumnInt64(0) })
	return v, err
}

// prepare brings the cache to version: from nothing, or from the schema an
// earlier Fumi left it with.
func (c *conn) prepare() error {
	v, err := c.version()
	switch {
	case err != nil:
		return err
	case v > version:
		return fmt.Errorf("%w: schema %d, this one makes %d", ErrNewer, v, version)
	case v == 0:
		// The one setting of the file's own, which no transaction takes.
		if err := c.db.Exec("PRAGMA journal_mode = WAL"); err != nil {
			return err
		}
		// The IDs of a cache begin past those of any before it, which
		// drafts, the outbox and the files opened may still name.
		ids := fmt.Sprintf("INSERT INTO sqlite_sequence (name, seq) VALUES ('messages', %d);", time.Now().UnixMilli())
		if err := c.step(schema+ids, base); err != nil {
			return fmt.Errorf("store: schema: %w", err)
		}
		v = base
	case v < base:
		return fmt.Errorf("%w: schema %d", ErrOlder, v)
	}
	for ; v < version; v++ {
		if err := c.step(upgrades[v-base], v+1); err != nil {
			return fmt.Errorf("store: upgrade to schema %d: %w", v+1, err)
		}
	}
	return nil
}

// step makes the cache one of schema version to, or leaves it as it was
// when that fails.
func (c *conn) step(sql string, to int64) error {
	if err := c.db.Exec("BEGIN IMMEDIATE"); err != nil {
		return err
	}
	err := c.db.Exec(sql + fmt.Sprintf("PRAGMA user_version = %d;", to))
	if err == nil {
		err = c.db.Exec("COMMIT")
	}
	if err != nil {
		c.db.Exec("ROLLBACK")
	}
	return err
}

// OpenReadOnly opens the cache at path for reading alone, from another
// process while Fumi may be writing it. It never makes, changes or
// upgrades the cache, and refuses one of any other schema version; as any
// connection does, SQLite makes the cache's -wal and -shm files when they
// are not there. A Store it returns has no writing connection: only its
// reading methods may be called.
func OpenReadOnly(path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	r, err := openConn(path, true)
	if err != nil {
		return nil, damaged(err)
	}
	var v int64
	err = r.db.Exec("PRAGMA query_only = ON")
	if err == nil {
		v, err = r.version()
	}
	switch {
	case err != nil:
	case v > version:
		err = fmt.Errorf("%w: schema %d, this one reads %d", ErrNewer, v, version)
	case v < version:
		err = fmt.Errorf("%w: schema %d, this one reads %d", ErrOlder, v, version)
	}
	if err != nil {
		r.close()
		return nil, damaged(err)
	}
	return &Store{r: r, listeners: map[int]func(Change){}}, nil
}

func (s *Store) Close() error {
	if s.w == nil {
		return s.r.close()
	}
	return errors.Join(s.w.close(), s.r.close())
}

// OnChange calls fn, on the writing goroutine, after each write. It
// returns a function that removes it.
func (s *Store) OnChange(fn func(Change)) (off func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.next
	s.next++
	s.listeners[id] = fn
	return func() {
		s.mu.Lock()
		delete(s.listeners, id)
		s.mu.Unlock()
	}
}

func (s *Store) changed(c Change) {
	s.mu.Lock()
	fns := make([]func(Change), 0, len(s.listeners))
	for _, fn := range s.listeners {
		fns = append(fns, fn)
	}
	s.mu.Unlock()
	for _, fn := range fns {
		fn(c)
	}
}

// conn is a connection with its prepared statements, one caller at a time.
type conn struct {
	mu    sync.Mutex
	db    *sqlite3.Conn
	stmts map[string]*sqlite3.Stmt
}

func openConn(path string, readOnly bool) (*conn, error) {
	flags := sqlite3.OPEN_READWRITE | sqlite3.OPEN_CREATE
	if readOnly {
		flags = sqlite3.OPEN_READONLY
	}
	db, err := sqlite3.OpenFlags(path, flags)
	if err != nil {
		return nil, err
	}
	// Before fts5.Register, which fails at once on a cache another
	// connection holds locked without it.
	db.BusyTimeout(10 * time.Second)
	if err := fts5.Register(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := db.Exec("PRAGMA foreign_keys = ON; PRAGMA synchronous = NORMAL;"); err != nil {
		db.Close()
		return nil, err
	}
	return &conn{db: db, stmts: map[string]*sqlite3.Stmt{}}, nil
}

// ErrClosed is what the store answers after Close: work started in the
// background may still reach it as Fumi quits.
var ErrClosed = errors.New("store: closed")

func (c *conn) close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.db == nil {
		return nil
	}
	for _, s := range c.stmts {
		s.Close()
	}
	err := c.db.Close()
	c.db = nil
	return err
}

// stmt returns q prepared, with its bindings cleared. The caller holds mu.
func (c *conn) stmt(q string, args []any) (*sqlite3.Stmt, error) {
	if c.db == nil {
		return nil, ErrClosed
	}
	s, ok := c.stmts[q]
	if ok {
		s.Reset()
		s.ClearBindings()
	} else {
		var err error
		if s, _, err = c.db.Prepare(q); err != nil {
			return nil, fmt.Errorf("store: %w: %s", err, q)
		}
		c.stmts[q] = s
	}
	for i, a := range args {
		var err error
		switch v := a.(type) {
		case nil:
			err = s.BindNull(i + 1)
		case int:
			err = s.BindInt64(i+1, int64(v))
		case int64:
			err = s.BindInt64(i+1, v)
		case uint32:
			err = s.BindInt64(i+1, int64(v))
		case uint64:
			err = s.BindInt64(i+1, int64(v))
		case bool:
			err = s.BindBool(i+1, v)
		case string:
			err = s.BindText(i+1, v)
		case []byte:
			err = s.BindBlob(i+1, v)
		default:
			err = fmt.Errorf("store: cannot bind %T", a)
		}
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (c *conn) exec(q string, args ...any) error {
	s, err := c.stmt(q, args)
	if err != nil {
		return err
	}
	return s.Exec()
}

// query runs q, calling row for each of its rows.
func (c *conn) query(q string, args []any, row func(*sqlite3.Stmt)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.queryLocked(q, args, row)
}

func (c *conn) queryLocked(q string, args []any, row func(*sqlite3.Stmt)) error {
	s, err := c.stmt(q, args)
	if err != nil {
		return err
	}
	for s.Step() {
		row(s)
	}
	err = s.Err()
	s.Reset()
	return err
}

// tx runs fn in a transaction of the writing connection.
func (s *Store) tx(fn func(c *conn) error) error {
	c := s.w
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.db == nil {
		return ErrClosed
	}
	if err := c.db.Exec("BEGIN IMMEDIATE"); err != nil {
		return err
	}
	if err := fn(c); err != nil {
		c.db.Exec("ROLLBACK")
		return err
	}
	return c.db.Exec("COMMIT")
}

// listed is the values of a list, for IN. SQLite takes at most 32,766
// placeholders, and a whole mailbox can have more messages than that.
const listed = "(SELECT value FROM json_each(?))"

// list is v as the argument of listed.
func list[T int64 | uint32](v []T) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// placeholders returns "?, ?, …" for n values.
func placeholders(n int) string {
	if n == 0 {
		return "NULL"
	}
	b := make([]byte, 0, 3*n)
	for i := range n {
		if i > 0 {
			b = append(b, ", "...)
		}
		b = append(b, '?')
	}
	return string(b)
}
