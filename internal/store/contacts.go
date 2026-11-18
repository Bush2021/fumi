package store

import (
	"sort"
	"strings"

	"github.com/ncruces/go-sqlite3"
)

// Contact is an address the account wrote to or heard from.
type Contact struct {
	Name, Addr string
	score      float64
}

// Contacts returns the addresses of an account whose name or address has
// query, those written to most first, then those heard from most, at most
// limit, but those of skip, as the account's own.
func (s *Store) Contacts(account, query string, limit int, skip ...string) ([]Contact, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, nil
	}
	like := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(q) + "%"
	byAddr := map[string]*Contact{}
	add := func(name, addr string, weight float64) {
		addr = strings.ToLower(addr)
		if addr == "" {
			return
		}
		c, ok := byAddr[addr]
		if !ok {
			c = &Contact{Addr: addr}
			byAddr[addr] = c
		}
		if c.Name == "" {
			c.Name = name
		}
		c.score += weight
	}
	// Those written to, from the recipients of the sent messages.
	err := s.r.query(`SELECT json_extract(j.value, '$.Name'), json_extract(j.value, '$.Addr')
		FROM messages m JOIN mailboxes x ON x.id = m.mailbox,
		json_each(m.recipients, '$.To') j
		WHERE m.account = ? AND x.role = 'sent'
		AND (lower(json_extract(j.value, '$.Addr')) LIKE ? ESCAPE '!' OR lower(json_extract(j.value, '$.Name')) LIKE ? ESCAPE '!')`,
		[]any{account, like, like}, func(st *sqlite3.Stmt) { add(st.ColumnText(0), st.ColumnText(1), 4) })
	if err != nil {
		return nil, err
	}
	err = s.r.query(`SELECT from_name, from_addr, count(*) FROM messages
		WHERE account = ? AND (lower(from_addr) LIKE ? ESCAPE '!' OR lower(from_name) LIKE ? ESCAPE '!') GROUP BY from_addr`,
		[]any{account, like, like}, func(st *sqlite3.Stmt) { add(st.ColumnText(0), st.ColumnText(1), float64(st.ColumnInt(2))) })
	if err != nil {
		return nil, err
	}
	out := make([]Contact, 0, len(byAddr))
	for _, c := range byAddr {
		skipped := false
		for _, a := range skip {
			skipped = skipped || strings.EqualFold(a, c.Addr)
		}
		// Mail no one reads replies to.
		local, _, _ := strings.Cut(c.Addr, "@")
		if skipped || strings.Contains(local, "noreply") || strings.Contains(local, "no-reply") {
			continue
		}
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].Addr < out[j].Addr
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
