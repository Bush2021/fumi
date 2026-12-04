package store

import (
	"strings"
	"time"
	"unicode"

	"github.com/ncruces/go-sqlite3"
)

// cjk tells the letters of scripts written without spaces between words,
// which the index cuts into single letters and pairs of them.
func cjk(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

// indexText writes text for the index, whose tokenizer splits words at
// spaces and punctuation: each run of CJK letters becomes its letters and
// each pair of them, so that a search for one letter or for several in a
// row finds it.
func indexText(s string) string {
	var b strings.Builder
	var run []rune
	flush := func() {
		if len(run) == 0 {
			return
		}
		b.WriteByte(' ')
		for _, r := range run {
			b.WriteRune(r)
			b.WriteByte(' ')
		}
		for i := 0; i+1 < len(run); i++ {
			b.WriteRune(run[i])
			b.WriteRune(run[i+1])
			b.WriteByte(' ')
		}
		run = run[:0]
	}
	for _, r := range s {
		if cjk(r) {
			run = append(run, r)
			continue
		}
		flush()
		b.WriteRune(r)
	}
	flush()
	return b.String()
}

// phrase is the FTS5 phrase that finds term in text indexed by indexText:
// the pairs of its CJK letters in a row, or its one letter.
func phrase(term string) string {
	var words []string
	var run []rune
	flush := func() {
		switch len(run) {
		case 0:
		case 1:
			words = append(words, string(run))
		default:
			for i := 0; i+1 < len(run); i++ {
				words = append(words, string(run[i:i+2]))
			}
		}
		run = run[:0]
	}
	var word strings.Builder
	endWord := func() {
		if word.Len() > 0 {
			words = append(words, word.String())
			word.Reset()
		}
	}
	for _, r := range term {
		switch {
		case cjk(r):
			endWord()
			run = append(run, r)
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			flush()
			word.WriteRune(r)
		default:
			flush()
			endWord()
		}
	}
	flush()
	endWord()
	if len(words) == 0 {
		return ""
	}
	p := "\"" + strings.Join(words, " ") + "\""
	if !strings.ContainsFunc(term, cjk) {
		// The last word may be half typed.
		p += "*"
	}
	return p
}

// Query is a search as the user typed it.
type Query struct {
	Expr Expr
	// Also are messages a search on the server found, which match as the
	// index's do: the index has only the words of bodies fetched.
	Also []int64
	// Mailboxes, when there are any, are those the messages must be in;
	// without them, they are in any but the trash and the junk.
	Mailboxes []int64
	// Since and Until, when not zero, bound the messages' dates: from
	// Since, before Until.
	Since, Until time.Time
}

// Term is a word of a search, with its key, as from:ada, or none.
type Term struct {
	Key, Value string
}

// Terms returns the terms of what the user typed that a message must all
// have, their keys lowercase, for a server's search.
func Terms(s string) []Term {
	var out []Term
	for _, e := range Parse(s).Terms() {
		out = append(out, Term{e.Key, e.Value})
	}
	return out
}

// ParseQuery reads what the user typed in the search field.
func ParseQuery(s string) Query { return Query{Expr: Parse(s)} }

// Search returns the threads of an account, or of every account when it is
// "", with messages that match q, the latest first, at most limit of them.
func (s *Store) Search(account string, q Query, limit int) ([]Hit, error) {
	cond, args, words := q.Expr.where(compiling{now: time.Now(), also: q.Also})
	if !words && len(q.Mailboxes) == 0 && q.Since.IsZero() && q.Until.IsZero() {
		return nil, nil
	}
	var where strings.Builder
	where.WriteString(visible)
	if words {
		where.WriteString(" AND " + cond)
	}
	if len(q.Mailboxes) > 0 {
		where.WriteString(" AND m.mailbox IN (" + placeholders(len(q.Mailboxes)) + ")")
		args = append(args, anys(q.Mailboxes)...)
	} else {
		// As ThreadRows of a search, which shows none of the trash or the
		// junk: a thread found only there would be a blank row.
		where.WriteString(" AND x.role NOT IN ('trash', 'junk')")
	}
	if account != "" {
		where.WriteString(" AND m.account = ?")
		args = append(args, account)
	}
	if !q.Since.IsZero() {
		where.WriteString(" AND m.date >= ?")
		args = append(args, q.Since.Unix())
	}
	if !q.Until.IsZero() {
		where.WriteString(" AND m.date < ?")
		args = append(args, q.Until.Unix())
	}
	args = append(args, limit)
	var hits []Hit
	err := s.r.query("SELECT m.thread, max(m.date) AS d, m.account FROM messages m JOIN mailboxes x ON x.id = m.mailbox WHERE "+where.String()+" GROUP BY m.thread ORDER BY d DESC LIMIT ?",
		args, func(st *sqlite3.Stmt) { hits = append(hits, Hit{st.ColumnInt64(0), st.ColumnText(2)}) })
	return hits, err
}

// Hit is a thread a search finds, of an account.
type Hit struct {
	Thread  int64
	Account string
}
