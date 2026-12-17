package imapsync

import (
	"context"
	"errors"
	"strings"

	"github.com/emersion/go-imap/v2"

	"github.com/Bush2021/fumi/internal/store"
)

// criteria makes the IMAP search of what the user typed; false when it
// has nothing the server knows better than the cache, as words.
func criteria(query string) (*imap.SearchCriteria, bool) {
	c := &imap.SearchCriteria{}
	words := false
	header := func(key, val string) {
		c.Header = append(c.Header, imap.SearchCriteriaHeaderField{Key: key, Value: val})
		words = true
	}
	for _, t := range store.Terms(query) {
		switch t.Key {
		case "from", "to", "cc", "subject":
			header(map[string]string{"from": "From", "to": "To", "cc": "Cc", "subject": "Subject"}[t.Key], t.Value)
		case "is":
			switch strings.ToLower(t.Value) {
			case "unread":
				c.NotFlag = append(c.NotFlag, imap.FlagSeen)
			case "starred", "flagged":
				c.Flag = append(c.Flag, imap.FlagFlagged)
			}
		case "with":
			field := func(key string) imap.SearchCriteria {
				return imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: key, Value: t.Value}}}
			}
			c.Or = append(c.Or, [2]imap.SearchCriteria{field("From"), {Or: [][2]imap.SearchCriteria{{field("To"), field("Cc")}}}})
			words = true
		case "has":
		case "":
			c.Text = append(c.Text, t.Value)
			words = true
		default:
			c.Text = append(c.Text, t.Key+":"+t.Value)
			words = true
		}
	}
	return c, words
}

// Search searches every mailbox but the trash and the junk, on the
// connection for what the user opens.
func (e *Engine) Search(ctx context.Context, query string) ([]int64, error) {
	c, ok := criteria(query)
	if !ok {
		return nil, nil
	}
	boxes, err := e.cfg.Store.Mailboxes(e.cfg.Account.ID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	err = e.onFetch(ctx, func() error {
		ids = ids[:0]
		for _, b := range boxes {
			if b.NoSelect || b.Role == store.RoleTrash || b.Role == store.RoleJunk {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := e.fetchConn.Select(b.Name, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
				if _, ok := errors.AsType[*imap.Error](err); ok {
					continue
				}
				return err
			}
			e.selected = b.Name
			data, err := e.fetchConn.UIDSearch(c, nil).Wait()
			if err != nil {
				if _, ok := errors.AsType[*imap.Error](err); ok {
					continue
				}
				return err
			}
			got, err := e.cfg.Store.IDsOf(b.ID, uids(data.AllUIDs()))
			if err != nil {
				return err
			}
			ids = append(ids, got...)
		}
		return nil
	})
	return ids, err
}
