package imapsync

import (
	"context"
	"errors"

	"github.com/Bush2021/fumi/internal/store"
)

// mailbox returns a mailbox of the account and all of them.
func (e *Engine) mailbox(id int64) (store.Mailbox, []store.Mailbox, error) {
	boxes, err := e.cfg.Store.Mailboxes(e.cfg.Account.ID)
	if err != nil {
		return store.Mailbox{}, nil, err
	}
	b, ok := find2(boxes, id)
	if !ok {
		return b, boxes, errors.New("the mailbox is gone")
	}
	return b, boxes, nil
}

func (e *Engine) CreateMailbox(ctx context.Context, parent int64, name string) error {
	full := name
	if parent != 0 {
		p, boxes, err := e.mailbox(parent)
		if err != nil {
			return err
		}
		delim := p.Delim
		for _, b := range boxes {
			if delim == "" {
				delim = b.Delim
			}
		}
		if delim == "" {
			return errors.New("the server keeps no mailboxes inside others")
		}
		full = p.Name + delim + name
	}
	err := e.onFetch(ctx, func() error { return e.fetchConn.Create(full, nil).Wait() })
	if err == nil {
		e.Wake()
	}
	return err
}

func (e *Engine) RenameMailbox(ctx context.Context, id int64, name string) error {
	b, _, err := e.mailbox(id)
	if err != nil {
		return err
	}
	full := b.Name[:len(b.Name)-len(b.Leaf())] + name
	e.leave(b.Name)
	if err := e.onFetch(ctx, func() error { return e.fetchConn.Rename(b.Name, full, nil).Wait() }); err != nil {
		return err
	}
	if err := e.cfg.Store.RenameMailbox(e.cfg.Account.ID, b.Name, full); err != nil {
		return err
	}
	e.Wake()
	return nil
}

// DeleteMailbox deletes the mailboxes inside first: a server deletes only
// the mailbox named, leaving those inside it in a name that holds no mail.
func (e *Engine) DeleteMailbox(ctx context.Context, id int64) error {
	b, boxes, err := e.mailbox(id)
	if err != nil {
		return err
	}
	for _, x := range append(store.Inside(boxes, b), b) {
		e.leave(x.Name)
		if err := e.onFetch(ctx, func() error { return e.fetchConn.Delete(x.Name).Wait() }); err != nil {
			return err
		}
	}
	e.Wake()
	return nil
}

// leave closes the connection for what the user opens when it has a
// mailbox selected that is about to be renamed or deleted.
func (e *Engine) leave(mailbox string) {
	e.fetchMu.Lock()
	defer e.fetchMu.Unlock()
	if e.selected == mailbox {
		e.closeFetch()
	}
}
