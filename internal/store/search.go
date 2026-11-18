package store

import (
	"strings"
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

// Query is a search as the user typed it: words, which a message must all
// have, and terms with a key, as from:ada or is:unread.
type Query struct {
	Match      string // FTS5's query
	Unread     bool
	Flagged    bool
	Attachment bool
	// Also are messages a search on the server found, which match as the
	// index's do: the index has only the words of bodies fetched.
	Also []int64
}

// Term is a word of a search, with its key, as from:ada, or none.
type Term struct {
	Key, Value string
}

// Terms splits what the user typed into its terms, their keys lowercase.
func Terms(s string) []Term {
	var out []Term
	for _, f := range fields(s) {
		if key, val, ok := strings.Cut(f, ":"); ok && val != "" && key != "" && !strings.HasPrefix(val, "//") {
			out = append(out, Term{strings.ToLower(key), val})
			continue
		}
		out = append(out, Term{Value: f})
	}
	return out
}

// ParseQuery reads what the user typed in the search field.
func ParseQuery(s string) Query {
	var q Query
	var parts []string
	for _, f := range fields(s) {
		key, val, ok := strings.Cut(f, ":")
		if ok && val != "" {
			switch strings.ToLower(key) {
			case "from", "to", "cc":
				column := map[string]string{"from": "sender", "to": "recipient", "cc": "cc"}[strings.ToLower(key)]
				if p := phrase(val); p != "" {
					parts = append(parts, column+" : "+p)
				}
				continue
			case "subject":
				if p := phrase(val); p != "" {
					parts = append(parts, "subject : "+p)
				}
				continue
			case "is":
				switch strings.ToLower(val) {
				case "unread":
					q.Unread = true
					continue
				case "starred", "flagged":
					q.Flagged = true
					continue
				}
			case "has":
				if strings.HasPrefix(strings.ToLower(val), "attachment") {
					q.Attachment = true
					continue
				}
			}
		}
		if p := phrase(f); p != "" {
			parts = append(parts, p)
		}
	}
	q.Match = strings.Join(parts, " AND ")
	return q
}

// fields splits s at spaces outside double quotes.
func fields(s string) []string {
	var out []string
	var b strings.Builder
	quoted := false
	for _, r := range s {
		switch {
		case r == '"':
			quoted = !quoted
		case unicode.IsSpace(r) && !quoted:
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
		default:
			b.WriteRune(r)
		}
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// Search returns the threads of an account, or of every account when it is
// "", with messages that match q, the latest first, at most limit of them.
func (s *Store) Search(account string, q Query, limit int) ([]Hit, error) {
	// As ThreadRows of a search, which shows none of the trash or the junk:
	// a thread found only there would be a blank row.
	where := visible + " AND x.role NOT IN ('trash', 'junk')"
	var args []any
	if account != "" {
		where += " AND m.account = ?"
		args = append(args, account)
	}
	if q.Match != "" {
		match := "m.id IN (SELECT rowid FROM search WHERE search MATCH ?)"
		args = append(args, q.Match)
		if len(q.Also) > 0 {
			match = "(" + match + " OR m.id IN (" + placeholders(len(q.Also)) + "))"
			args = append(args, anys(q.Also)...)
		}
		where += " AND " + match
	}
	from := "messages m JOIN mailboxes x ON x.id = m.mailbox"
	if q.Unread {
		where += " AND m.flags & 1 = 0"
	}
	if q.Flagged {
		where += " AND m.flags & 2 != 0"
	}
	if q.Attachment {
		where += " AND m.attachments"
	}
	if q.Match == "" && !q.Unread && !q.Flagged && !q.Attachment {
		return nil, nil
	}
	args = append(args, limit)
	var hits []Hit
	err := s.r.query("SELECT m.thread, max(m.date) AS d, m.account FROM "+from+" WHERE "+where+" GROUP BY m.thread ORDER BY d DESC LIMIT ?",
		args, func(st *sqlite3.Stmt) { hits = append(hits, Hit{st.ColumnInt64(0), st.ColumnText(2)}) })
	return hits, err
}

// Hit is a thread a search finds, of an account.
type Hit struct {
	Thread  int64
	Account string
}
