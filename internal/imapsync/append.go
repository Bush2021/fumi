package imapsync

import (
	"context"
	"errors"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/Bush2021/fumi/internal/store"
)

// ErrNoMailbox is an account without a mailbox of the role asked for.
var ErrNoMailbox = errors.New("the account has no such mailbox")

// role returns the account's mailbox of a role.
func (e *Engine) roleBox(role string) (store.Mailbox, error) {
	boxes, err := e.cfg.Store.Mailboxes(e.cfg.Account.ID)
	if err != nil {
		return store.Mailbox{}, err
	}
	b, ok := find(boxes, role)
	if !ok || b.NoSelect {
		return store.Mailbox{}, ErrNoMailbox
	}
	return b, nil
}

// onFetch runs fn on the connection for what the user does, once more on
// a new one when the server dropped it.
func (e *Engine) onFetch(ctx context.Context, fn func() error) error {
	e.fetchMu.Lock()
	defer e.fetchMu.Unlock()
	for attempt := 0; ; attempt++ {
		err := e.selectFetch(ctx, e.selected)
		if err == nil {
			err = fn()
		}
		if err == nil || attempt == 1 || errors.Is(err, ErrAuth) || ctx.Err() != nil {
			return err
		}
		if _, ok := errors.AsType[*imap.Error](err); ok {
			return err
		}
		e.closeFetch()
	}
}

// Append adds a message to the account's mailbox of a role, as a sent
// message to the Sent mailbox, and syncs it into the cache. It returns its
// UID where the server tells (UIDPLUS), else 0.
func (e *Engine) Append(ctx context.Context, role string, raw []byte, flags ...imap.Flag) (uint32, error) {
	b, err := e.roleBox(role)
	if err != nil {
		return 0, err
	}
	var uid uint32
	err = e.onFetch(ctx, func() error {
		cmd := e.fetchConn.Append(b.Name, int64(len(raw)), &imap.AppendOptions{Flags: flags, Time: time.Now()})
		if _, err := cmd.Write(raw); err != nil {
			cmd.Close()
			return err
		}
		if err := cmd.Close(); err != nil {
			return err
		}
		data, err := cmd.Wait()
		if err != nil {
			return err
		}
		uid = uint32(data.UID)
		return nil
	})
	if err == nil {
		e.Wake()
	}
	return uid, err
}

// DiscardDrafts deletes from the Drafts mailbox the copies of a draft, by
// its Message-ID, but the one of UID keep: the copies its saves left, or
// all of them, with keep 0, once it is sent or thrown away. They are
// expunged only where UIDPLUS limits the expunge to them.
func (e *Engine) DiscardDrafts(ctx context.Context, messageID string, keep uint32) error {
	b, err := e.roleBox(store.RoleDrafts)
	if err != nil {
		return err
	}
	err = e.onFetch(ctx, func() error {
		c := e.fetchConn
		if _, err := c.Select(b.Name, nil).Wait(); err != nil {
			return err
		}
		// The connection reads with its mailbox read-only.
		e.selected = ""
		data, err := c.UIDSearch(&imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Message-ID", Value: messageID}}}, nil).Wait()
		if err != nil {
			return err
		}
		set := imap.UIDSet{}
		for _, u := range data.AllUIDs() {
			if uint32(u) != keep {
				set.AddNum(u)
			}
		}
		if len(set) == 0 {
			return nil
		}
		return expunge(c, set, false)
	})
	if err == nil {
		e.Wake()
	}
	return err
}
