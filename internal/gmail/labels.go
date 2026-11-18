package gmail

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/store"
)

// Labels nest by their names, "Parent/Child", as Gmail shows them.

// label returns a user label's mailbox and every mailbox of the account.
func (e *Engine) label(id int64) (store.Mailbox, []store.Mailbox, error) {
	boxes, err := e.cfg.Store.Mailboxes(e.account())
	if err != nil {
		return store.Mailbox{}, nil, err
	}
	i := slices.IndexFunc(boxes, func(b store.Mailbox) bool { return b.ID == id })
	if i < 0 {
		return store.Mailbox{}, boxes, errors.New("the label is gone")
	}
	if boxes[i].Role != "" || boxes[i].Remote == "" {
		return store.Mailbox{}, boxes, errors.New("gmail: a system label cannot change")
	}
	return boxes[i], boxes, nil
}

func (e *Engine) CreateMailbox(ctx context.Context, parent int64, name string) error {
	full := name
	if parent != 0 {
		p, _, err := e.label(parent)
		if err != nil {
			return err
		}
		full = p.Name + "/" + name
	}
	err := e.call(ctx, costLabels, backend.Request{Method: "POST", Path: "/labels",
		Body: map[string]string{"name": full, "labelListVisibility": "labelShow", "messageListVisibility": "show"}}, nil)
	if err != nil {
		return err
	}
	_, err = e.syncLabels(ctx)
	return err
}

// RenameMailbox renames the labels inside too, as Gmail does: their names
// hold the parent's.
func (e *Engine) RenameMailbox(ctx context.Context, id int64, name string) error {
	b, boxes, err := e.label(id)
	if err != nil {
		return err
	}
	full := b.Name[:len(b.Name)-len(b.Leaf())] + name
	for _, x := range append([]store.Mailbox{b}, store.Inside(boxes, b)...) {
		to := full + x.Name[len(b.Name):]
		if err := e.call(ctx, costLabels, backend.Request{Method: "PATCH", Path: "/labels/" + x.Remote,
			Body: map[string]string{"name": to}}, nil); err != nil {
			return err
		}
	}
	if err := e.cfg.Store.RenameMailbox(e.account(), b.Name, full); err != nil {
		return err
	}
	_, err = e.syncLabels(ctx)
	return err
}

// DeleteMailbox deletes a label and those inside it; their messages stay,
// in All Mail and their other labels.
func (e *Engine) DeleteMailbox(ctx context.Context, id int64) error {
	b, boxes, err := e.label(id)
	if err != nil {
		return err
	}
	for _, x := range append(store.Inside(boxes, b), b) {
		err := e.call(ctx, costLabels, backend.Request{Method: "DELETE", Path: "/labels/" + x.Remote}, nil)
		if err != nil && backend.StatusOf(err) != http.StatusNotFound {
			return err
		}
	}
	_, err = e.syncLabels(ctx)
	return err
}
