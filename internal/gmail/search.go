package gmail

import (
	"context"
	"net/url"
	"strings"
	"unicode"

	"github.com/Bush2021/fumi/internal/backend"
)

// Search asks Gmail, whose search syntax the user's is, for the newest
// hundred messages it finds; those the cache lacks yet, as of a first sync
// still going, are read into it.
func (e *Engine) Search(ctx context.Context, query string) ([]int64, error) {
	var resp struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	q := url.Values{"q": {withTerms(query)}, "maxResults": {"100"}}
	if err := e.call(ctx, costList, backend.Request{Method: "GET", Path: "/messages?" + q.Encode()}, &resp); err != nil {
		return nil, err
	}
	boxes, err := e.cfg.Store.Mailboxes(e.account())
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, m := range resp.Messages {
		copies, err := e.cfg.Store.ByRemote(e.account(), m.ID)
		if err == nil && len(copies) == 0 {
			if err = e.read(ctx, boxes, m.ID); err == nil {
				copies, err = e.cfg.Store.ByRemote(e.account(), m.ID)
			}
		}
		if err != nil {
			return ids, err
		}
		for _, c := range copies {
			ids = append(ids, c.ID)
		}
	}
	return ids, nil
}

// withTerms writes each with: of a query as the from:, to: and cc: it
// stands for, which Gmail's search has and with: not.
func withTerms(query string) string {
	var b strings.Builder
	rs := []rune(query)
	phrase := false // inside quotation marks, where with: is a word
	for i := 0; i < len(rs); {
		start := !phrase && (i == 0 || unicode.IsSpace(rs[i-1]) || rs[i-1] == '(' || rs[i-1] == '-')
		if !start || !strings.HasPrefix(strings.ToLower(string(rs[i:min(i+5, len(rs))])), "with:") {
			if rs[i] == '"' {
				phrase = !phrase
			}
			b.WriteRune(rs[i])
			i++
			continue
		}
		j, quoted := i+5, false
		for ; j < len(rs); j++ {
			if rs[j] == '"' {
				quoted = !quoted
			} else if !quoted && (unicode.IsSpace(rs[j]) || rs[j] == '(' || rs[j] == ')') {
				break
			}
		}
		v := string(rs[i+5 : j])
		if v == "" {
			b.WriteString(string(rs[i:j]))
		} else {
			b.WriteString("{from:" + v + " to:" + v + " cc:" + v + "}")
		}
		i = j
	}
	return b.String()
}
