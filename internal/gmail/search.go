package gmail

import (
	"context"
	"net/url"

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
	q := url.Values{"q": {query}, "maxResults": {"100"}}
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
