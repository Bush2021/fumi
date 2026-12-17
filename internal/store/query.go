package store

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Expr is a search parsed: a term, or terms joined by AND or OR, or one
// negated.
type Expr struct {
	Op ExprOp
	// Key and Value are a term's, as from:ada; Key is lowercase, and empty
	// for words.
	Key, Value string
	Kids       []Expr
}

// ExprOp is what an Expr is.
type ExprOp int

const (
	OpTerm ExprOp = iota
	OpAnd
	OpOr
	OpNot
)

// Parse reads a search as Gmail's: terms a message must all have, OR
// between two for either, a leading - for its absence, parentheses to
// group, double quotes around a phrase. Terms with a key are from:, to:,
// cc:, with: (any of the three), subject:, filename:, has:attachment,
// is:unread, is:read, is:starred, in: a mailbox but the trash and the junk, after: and before: a date, newer_than: and
// older_than: an age as 3d, 2w, 1m or 1y, and larger: and smaller: a
// size as 500K or 2M.
func Parse(s string) Expr {
	p := parser{toks: tokens(s)}
	var kids []Expr
	for p.i < len(p.toks) {
		if e, ok := p.and(); ok {
			kids = append(kids, e)
		} else {
			p.i++ // a stray )
		}
	}
	return and(kids)
}

// Empty tells a search of no terms.
func (e Expr) Empty() bool { return e.Op == OpAnd && len(e.Kids) == 0 }

// Terms returns the terms of e that a message must have, leaving out
// those under OR or NOT, as a server whose search knows only terms all
// given asks.
func (e Expr) Terms() []Expr {
	switch e.Op {
	case OpTerm:
		return []Expr{e}
	case OpAnd:
		var out []Expr
		for _, k := range e.Kids {
			out = append(out, k.Terms()...)
		}
		return out
	}
	return nil
}

func and(kids []Expr) Expr {
	if len(kids) == 1 {
		return kids[0]
	}
	return Expr{Op: OpAnd, Kids: kids}
}

// token is a piece of a search: "(", ")", "-", "OR", or a term.
type token struct {
	kind  byte // '(', ')', '-', '|' for OR, 't' for a term
	key   string
	value string
}

func tokens(s string) []token {
	var out []token
	rs := []rune(s)
	for i := 0; i < len(rs); {
		r := rs[i]
		switch {
		case unicode.IsSpace(r):
			i++
			continue
		case r == '(' || r == ')':
			out = append(out, token{kind: byte(r)})
			i++
			continue
		case r == '-' && i+1 < len(rs) && !unicode.IsSpace(rs[i+1]) && (i == 0 || unicode.IsSpace(rs[i-1]) || rs[i-1] == '('):
			out = append(out, token{kind: '-'})
			i++
			continue
		}
		// A term runs to a space or a parenthesis outside quotes.
		var b strings.Builder
		key, quoted := "", false
		for ; i < len(rs); i++ {
			r := rs[i]
			if r == '"' {
				quoted = !quoted
				continue
			}
			if !quoted && (unicode.IsSpace(r) || r == '(' || r == ')') {
				break
			}
			if !quoted && r == ':' && key == "" && b.Len() > 0 && !strings.HasPrefix(string(rs[i+1:]), "//") && validKey(b.String()) {
				key = strings.ToLower(b.String())
				b.Reset()
				continue
			}
			b.WriteRune(r)
		}
		v := b.String()
		switch {
		case key == "" && v == "OR":
			out = append(out, token{kind: '|'})
		case key != "" && v == "":
			out = append(out, token{kind: 't', value: key + ":"})
		case v != "" || key != "":
			out = append(out, token{kind: 't', key: key, value: v})
		}
	}
	return out
}

// validKey tells a word that may be a term's key: letters and _ only.
func validKey(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_') })
}

type parser struct {
	toks []token
	i    int
}

func (p *parser) peek() byte {
	if p.i < len(p.toks) {
		return p.toks[p.i].kind
	}
	return 0
}

// or reads terms joined by OR, which binds closer than the AND of terms
// side by side, as in Gmail.
func (p *parser) or() (Expr, bool) {
	first, ok := p.unary()
	if !ok {
		return Expr{}, false
	}
	kids := []Expr{first}
	for p.peek() == '|' {
		p.i++
		if p.peek() == 0 || p.peek() == ')' || p.peek() == '|' {
			break
		}
		next, ok := p.unary()
		if !ok {
			break
		}
		kids = append(kids, next)
	}
	if len(kids) == 1 {
		return first, true
	}
	return Expr{Op: OpOr, Kids: kids}, true
}

func (p *parser) and() (Expr, bool) {
	var kids []Expr
	for {
		switch p.peek() {
		case 0, ')':
			if len(kids) == 0 {
				return Expr{}, false
			}
			return and(kids), true
		case '|':
			p.i++ // an OR with nothing before it
			continue
		}
		if e, ok := p.or(); ok {
			kids = append(kids, e)
		}
	}
}

func (p *parser) unary() (Expr, bool) {
	t := p.toks[p.i]
	p.i++
	switch t.kind {
	case '-':
		if p.peek() == 0 {
			return Expr{}, false
		}
		e, ok := p.unary()
		if !ok {
			return Expr{}, false
		}
		return Expr{Op: OpNot, Kids: []Expr{e}}, true
	case '(':
		e, ok := p.and()
		if p.peek() == ')' {
			p.i++
		}
		return e, ok
	case 't':
		return Expr{Op: OpTerm, Key: t.key, Value: t.value}, true
	}
	return Expr{}, false
}

// where is the SQL condition on a message m of mailbox x that e asks for,
// and its arguments; ok is false for an expression that asks nothing.
func (e Expr) where(c compiling) (sql string, args []any, ok bool) {
	switch e.Op {
	case OpAnd, OpOr:
		var parts []string
		for _, k := range e.Kids {
			if s, a, ok := k.where(c); ok {
				parts = append(parts, s)
				args = append(args, a...)
			}
		}
		if len(parts) == 0 {
			return "", nil, false
		}
		join := " AND "
		if e.Op == OpOr {
			join = " OR "
		}
		return "(" + strings.Join(parts, join) + ")", args, true
	case OpNot:
		s, a, ok := e.Kids[0].where(c)
		if !ok {
			return "", nil, false
		}
		return "NOT " + s, a, true
	}
	return e.term(c)
}

// compiling is what turning an Expr into SQL needs.
type compiling struct {
	now time.Time
	// also are messages a server's search found, which match each term of
	// words as the index's do.
	also []int64
}

const matchSQL = "m.id IN (SELECT rowid FROM search WHERE search MATCH ?)"

func (e Expr) term(c compiling) (string, []any, bool) {
	now := c.now
	match := func(column, v string) (string, []any, bool) {
		p := phrase(v)
		if p == "" {
			return "", nil, false
		}
		if column != "" {
			p = column + " : " + p
		}
		if len(c.also) > 0 {
			return "(" + matchSQL + " OR m.id IN (" + placeholders(len(c.also)) + "))", append([]any{p}, anys(c.also)...), true
		}
		return matchSQL, []any{p}, true
	}
	v := e.Value
	switch e.Key {
	case "":
		return match("", v)
	case "from":
		return match("sender", v)
	case "to":
		return match("recipient", v)
	case "cc":
		return match("cc", v)
	case "with":
		return match("{sender recipient cc}", v)
	case "subject":
		return match("subject", v)
	case "is":
		switch strings.ToLower(v) {
		case "unread":
			return fmt.Sprintf("m.flags & %d = 0", Seen), nil, true
		case "read":
			return fmt.Sprintf("m.flags & %d != 0", Seen), nil, true
		case "starred", "flagged":
			return fmt.Sprintf("m.flags & %d != 0", Flagged), nil, true
		}
	case "has":
		if strings.HasPrefix(strings.ToLower(v), "attachment") {
			return "m.attachments != 0", nil, true
		}
	case "filename":
		return "EXISTS (SELECT 1 FROM json_each(m.structure, '$.Attachments') a WHERE instr(lower(a.value ->> 'Name'), lower(?)) > 0)", []any{v}, true
	case "in":
		switch role := strings.ToLower(v); role {
		case RoleInbox, RoleSent, RoleDrafts, RoleArchive:
			return "x.role = ?", []any{role}, true
		}
		return "(lower(x.name) = lower(?) OR lower(x.name) LIKE '%/' || lower(?) OR lower(x.name) LIKE '%.' || lower(?))", []any{v, v, v}, true
	case "after", "before":
		if t, ok := parseDay(v, now.Location()); ok {
			if e.Key == "after" {
				return "m.date >= ?", []any{t.Unix()}, true
			}
			return "m.date < ?", []any{t.Unix()}, true
		}
	case "newer_than", "older_than":
		if d, ok := parseAge(v, now); ok {
			if e.Key == "newer_than" {
				return "m.date >= ?", []any{d.Unix()}, true
			}
			return "m.date < ?", []any{d.Unix()}, true
		}
	case "larger", "smaller":
		if n, ok := parseSize(v); ok {
			if e.Key == "larger" {
				return "m.size > ?", []any{n}, true
			}
			return "m.size < ?", []any{n}, true
		}
	}
	// A key it does not know is words, as a URL's or a time's colon.
	return match("", e.Key+":"+v)
}

func parseDay(s string, loc *time.Location) (time.Time, bool) {
	for _, layout := range []string{"2006-01-02", "2006/01/02", "2006-1-2", "2006/1/2"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func parseAge(s string, now time.Time) (time.Time, bool) {
	if len(s) < 2 {
		return time.Time{}, false
	}
	n, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || n < 0 {
		return time.Time{}, false
	}
	switch s[len(s)-1] {
	case 'd', 'D':
		return now.AddDate(0, 0, -n), true
	case 'w', 'W':
		return now.AddDate(0, 0, -7*n), true
	case 'm', 'M':
		return now.AddDate(0, -n, 0), true
	case 'y', 'Y':
		return now.AddDate(-n, 0, 0), true
	}
	return time.Time{}, false
}

func parseSize(s string) (int64, bool) {
	mult := int64(1)
	switch strings.ToUpper(s[len(s)-1:]) {
	case "K":
		mult, s = 1<<10, s[:len(s)-1]
	case "M":
		mult, s = 1<<20, s[:len(s)-1]
	case "G":
		mult, s = 1<<30, s[:len(s)-1]
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 {
		return 0, false
	}
	return int64(f * float64(mult)), true
}
