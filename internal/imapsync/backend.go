package imapsync

import (
	"context"
	"errors"
	"fmt"

	"github.com/emersion/go-imap/v2"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
)

var _ backend.Engine = (*Engine)(nil)

// SaveDraft appends a draft to the Drafts mailbox, then deletes its older
// copies, where the server says the new one's UID.
func (e *Engine) SaveDraft(ctx context.Context, messageID string, raw []byte) error {
	uid, err := e.append(ctx, store.RoleDrafts, raw, imap.FlagDraft, imap.FlagSeen)
	if err == nil && uid != 0 {
		err = e.discardDrafts(ctx, "<"+messageID+">", uid)
	}
	return err
}

func (e *Engine) DiscardDraft(ctx context.Context, messageID string) error {
	return e.discardDrafts(ctx, "<"+messageID+">", 0)
}

// Send submits a message over the account's SMTP server.
func (e *Engine) Send(ctx context.Context, from string, rcpt []string, raw, _ []byte) error {
	a := e.cfg.Account
	if e.cfg.SMTP != nil {
		a.SMTP = e.cfg.SMTP()
	}
	if a.SMTP.Host == "" {
		return backend.ErrNoSMTP
	}
	pw, err := e.cfg.Password()
	if err != nil {
		return fmt.Errorf("%w: %v", backend.ErrAuth, err)
	}
	err = mailout.Send(ctx, a.SMTP, a.Username, pw, from, rcpt, raw)
	if errors.Is(err, mailout.ErrAuth) {
		return fmt.Errorf("%w: %v", backend.ErrAuth, err)
	}
	if mailout.Permanent(err) {
		return fmt.Errorf("%w: %v", backend.ErrPermanent, err)
	}
	return err
}

// KeepSent appends the copy to the Sent mailbox, as SMTP servers do not.
func (e *Engine) KeepSent(ctx context.Context, copy []byte) error {
	_, err := e.append(ctx, store.RoleSent, copy, imap.FlagSeen)
	if errors.Is(err, backend.ErrNoMailbox) {
		return nil
	}
	return err
}
