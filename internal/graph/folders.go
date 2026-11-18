package graph

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/store"
)

func (e *Engine) folder(id int64) (store.Mailbox, error) {
	boxes, err := e.cfg.Store.Mailboxes(e.account())
	if err != nil {
		return store.Mailbox{}, err
	}
	i := slices.IndexFunc(boxes, func(b store.Mailbox) bool { return b.ID == id })
	if i < 0 {
		return store.Mailbox{}, errors.New("the folder is gone")
	}
	return boxes[i], nil
}

func (e *Engine) CreateMailbox(ctx context.Context, parent int64, name string) error {
	path := "/me/mailFolders"
	if parent != 0 {
		p, err := e.folder(parent)
		if err != nil {
			return err
		}
		path += "/" + p.Remote + "/childFolders"
	}
	if err := e.api.Do(ctx, backend.Request{Method: "POST", Path: path, Body: map[string]string{"displayName": name}}, nil); err != nil {
		return err
	}
	return e.refolder(ctx)
}

func (e *Engine) RenameMailbox(ctx context.Context, id int64, name string) error {
	b, err := e.folder(id)
	if err != nil {
		return err
	}
	if err := e.api.Do(ctx, backend.Request{Method: "PATCH", Path: "/me/mailFolders/" + b.Remote,
		Body: map[string]string{"displayName": name}}, nil); err != nil {
		return err
	}
	if err := e.cfg.Store.RenameMailbox(e.account(), b.Name, b.Name[:len(b.Name)-len(b.Leaf())]+name); err != nil {
		return err
	}
	return e.refolder(ctx)
}

// DeleteMailbox deletes a folder, which Outlook keeps in Deleted Items
// with what it holds.
func (e *Engine) DeleteMailbox(ctx context.Context, id int64) error {
	b, err := e.folder(id)
	if err != nil {
		return err
	}
	err = e.api.Do(ctx, backend.Request{Method: "DELETE", Path: "/me/mailFolders/" + b.Remote}, nil)
	if err != nil && backend.StatusOf(err) != http.StatusNotFound {
		return err
	}
	return e.refolder(ctx)
}

// refolder reads the folders again, and syncs them soon.
func (e *Engine) refolder(ctx context.Context) error {
	_, err := e.syncFolders(ctx)
	e.Wake()
	return err
}
