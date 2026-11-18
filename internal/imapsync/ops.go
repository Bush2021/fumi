package imapsync

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/Bush2021/fumi/internal/store"
)

// schedule sets the timer for the next op due, or stops it.
func (e *Engine) schedule(t *time.Timer) {
	t.Stop()
	select {
	case <-t.C:
	default:
	}
	if due, ok := e.cfg.Store.NextOp(e.cfg.Account.ID); ok {
		t.Reset(max(time.Until(due), 0))
	}
}

// runOps makes on the server the ops due, a mailbox at a time, then syncs
// the mailboxes messages moved to.
func (e *Engine) runOps(ctx context.Context, c *imapclient.Client) error {
	ops, err := e.cfg.Store.DueOps(e.cfg.Account.ID, time.Now())
	if err != nil || len(ops) == 0 {
		return err
	}
	dests := map[int64]bool{}
	for len(ops) > 0 {
		n := 1
		for n < len(ops) && ops[n].Mailbox == ops[0].Mailbox {
			n++
		}
		if err := e.runMailboxOps(ctx, c, ops[:n], dests); err != nil {
			return err
		}
		ops = ops[n:]
	}
	for id := range dests {
		e.mu.Lock()
		b, ok := e.mailboxes[id]
		e.mu.Unlock()
		if ok {
			if err := e.syncMailbox(ctx, c, b); err != nil {
				return err
			}
		}
	}
	return nil
}

// opGroup is ops one command makes: the same change to several messages.
type opGroup struct {
	kind store.OpKind
	flag store.Flags
	set  bool
	dest int64
}

// runMailboxOps makes the ops of messages of one mailbox: flags first, so
// that a message read and then moved is read where it goes.
func (e *Engine) runMailboxOps(ctx context.Context, c *imapclient.Client, ops []store.Op, dests map[int64]bool) error {
	e.mu.Lock()
	b, ok := e.mailboxes[ops[0].Mailbox]
	e.mu.Unlock()
	if !ok {
		return e.refuse(ops, errors.New("the mailbox is gone"))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	sel, err := c.Select(b.Name, nil).Wait()
	if err != nil {
		return e.settle(ops, err)
	}
	// A mailbox made again gives its UIDs to other messages: the ops were
	// meant for messages that are gone, and the sync resets the mailbox.
	if b.UIDValidity != 0 && sel.UIDValidity != b.UIDValidity {
		return e.refuse(ops, errors.New("the mailbox was made again on the server"))
	}
	groups := map[opGroup][]store.Op{}
	var order []opGroup
	for _, op := range ops {
		g := opGroup{op.Kind, op.Flag, op.Set, op.Dest}
		if _, ok := groups[g]; !ok {
			order = append(order, g)
		}
		groups[g] = append(groups[g], op)
	}
	for _, flagsFirst := range []bool{true, false} {
		for _, g := range order {
			if (g.kind == store.OpFlag) != flagsFirst {
				continue
			}
			set := imap.UIDSet{}
			for _, op := range groups[g] {
				set.AddNum(imap.UID(op.UID))
			}
			var err error
			switch g.kind {
			case store.OpFlag:
				err = storeFlag(c, set, g.flag, g.set)
			case store.OpMove:
				e.mu.Lock()
				to, ok := e.mailboxes[g.dest]
				e.mu.Unlock()
				if !ok {
					err = &imap.Error{Type: imap.StatusResponseTypeNo, Text: "the mailbox to move to is gone"}
					break
				}
				err = move(c, set, to.Name)
				dests[g.dest] = true
			case store.OpExpunge:
				if b.Role != store.RoleTrash {
					err = &imap.Error{Type: imap.StatusResponseTypeNo, Text: "messages are deleted for good only from the trash"}
					break
				}
				err = expunge(c, set, true)
			}
			if err := e.settle(groups[g], err); err != nil {
				return err
			}
		}
	}
	return nil
}

// settle forgets ops made, or refused by the server, and returns an error
// that ends the session, which leaves them to try again.
func (e *Engine) settle(ops []store.Op, err error) error {
	if err == nil {
		return e.cfg.Store.FinishOps(e.cfg.Account.ID, ops, true)
	}
	if _, ok := errors.AsType[*imap.Error](err); ok {
		return e.refuse(ops, err)
	}
	return err
}

func (e *Engine) refuse(ops []store.Op, err error) error {
	log.Printf("imap %s: ops refused: %v", e.cfg.Account.Label(), err)
	if e.cfg.Refused != nil {
		e.cfg.Refused(err)
	}
	return e.cfg.Store.FinishOps(e.cfg.Account.ID, ops, false)
}

var flagNames = map[store.Flags]imap.Flag{store.Seen: imap.FlagSeen, store.Flagged: imap.FlagFlagged,
	store.Answered: imap.FlagAnswered, store.Draft: imap.FlagDraft, store.Deleted: imap.FlagDeleted}

func storeFlag(c *imapclient.Client, set imap.UIDSet, f store.Flags, on bool) error {
	name, ok := flagNames[f]
	if !ok {
		return fmt.Errorf("imapsync: no flag %d", f)
	}
	op := imap.StoreFlagsAdd
	if !on {
		op = imap.StoreFlagsDel
	}
	return c.Store(set, &imap.StoreFlags{Op: op, Silent: true, Flags: []imap.Flag{name}}, nil).Close()
}

// move moves messages to another mailbox. A server without MOVE gets a
// copy, and the messages marked deleted; they are expunged only where
// UIDPLUS limits the expunge to them, since a plain EXPUNGE would also take
// the messages another client marked deleted and meant to keep a while.
func move(c *imapclient.Client, set imap.UIDSet, to string) error {
	if c.Caps().Has(imap.CapMove) {
		_, err := c.Move(set, to).Wait()
		return err
	}
	if _, err := c.Copy(set, to).Wait(); err != nil {
		return err
	}
	return expunge(c, set, false)
}

// expunge marks messages deleted, and expunges them where UIDPLUS limits
// the expunge to them, or anyway when all is true, as in the trash.
func expunge(c *imapclient.Client, set imap.UIDSet, all bool) error {
	if err := storeFlag(c, set, store.Deleted, true); err != nil {
		return err
	}
	switch {
	case c.Caps().Has(imap.CapUIDPlus):
		return c.UIDExpunge(set).Close()
	case all:
		return c.Expunge().Close()
	}
	return nil
}
