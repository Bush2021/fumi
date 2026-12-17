package graph

import (
	"context"
	"net/url"
	"strings"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/store"
)

// kql is the search Graph's $search takes of what the user typed: its
// words, and its from:, to:, cc: and subject:, which Outlook's search
// language has too, and with: as its participants:. The flags of is:
// the cache knows already.
func kql(query string) string {
	var parts []string
	quote := func(s string) string {
		s = strings.ReplaceAll(s, `"`, "")
		if strings.ContainsAny(s, " \t") {
			return `\"` + s + `\"`
		}
		return s
	}
	for _, t := range store.Terms(query) {
		switch t.Key {
		case "from", "to", "cc", "subject":
			parts = append(parts, t.Key+":"+quote(t.Value))
		case "with":
			parts = append(parts, "participants:"+quote(t.Value))
		case "is", "has":
		case "":
			parts = append(parts, quote(t.Value))
		default:
			parts = append(parts, quote(t.Key+":"+t.Value))
		}
	}
	return strings.Join(parts, " ")
}

// Search asks Graph for the hundred messages that match best.
func (e *Engine) Search(ctx context.Context, query string) ([]int64, error) {
	k := kql(query)
	if k == "" {
		return nil, nil
	}
	var page struct {
		Value []message `json:"value"`
	}
	path := "/me/messages?$select=id&$top=100&$search=" + url.QueryEscape(`"`+k+`"`)
	if err := e.api.Do(ctx, backend.Request{Method: "GET", Path: path}, &page); err != nil {
		return nil, err
	}
	var ids []int64
	for _, m := range page.Value {
		copies, err := e.cfg.Store.ByRemote(e.account(), m.ID)
		if err != nil {
			return ids, err
		}
		for _, c := range copies {
			ids = append(ids, c.ID)
		}
	}
	return ids, nil
}
