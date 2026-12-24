package app

import (
	"context"
	"errors"
	"log"
	"os"
	"slices"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// onMain runs fn on the main thread, which owns the app's state, and
// returns what it returns.
func onMain[T any](a *App, fn func() T) T {
	ch := make(chan T, 1)
	a.post(func() { ch <- fn() })
	return <-ch
}

func (a *App) account(id string) (config.Account, bool) {
	for _, acc := range a.accounts.List {
		if acc.ID == id {
			return acc, true
		}
	}
	return config.Account{}, false
}

// kickSender makes the sender look at the outbox now.
func (a *App) kickSender() {
	select {
	case a.sendKick <- struct{}{}:
	default:
	}
}

// runSender sends what the outbox holds, then keeps its copy in the Sent
// mailbox, trying again later what failed for a while.
func (a *App) runSender(ctx context.Context) {
	retry := map[string]time.Time{}
	tries := map[string]int{}
	for {
		wait := time.Hour
		items, err := a.outbox.List()
		if err != nil {
			log.Printf("outbox: %v", err)
		}
		for _, it := range items {
			if it.Stuck {
				continue
			}
			if time.Now().Before(it.Due) {
				wait = min(wait, time.Until(it.Due))
				continue
			}
			if at, ok := retry[it.ID]; ok && time.Now().Before(at) {
				wait = min(wait, time.Until(at))
				continue
			}
			if !a.outbox.Claim(it.ID) {
				continue
			}
			err := a.sendItem(ctx, it)
			a.outbox.Release(it.ID)
			if err != nil {
				tries[it.ID]++
				backoff := min(30*time.Second<<min(tries[it.ID]-1, 5), 15*time.Minute)
				retry[it.ID] = time.Now().Add(backoff)
				wait = min(wait, backoff)
			} else {
				delete(retry, it.ID)
				delete(tries, it.ID)
			}
		}
		a.post(a.loadOutbox)
		select {
		case <-ctx.Done():
			return
		case <-a.sendKick:
		case <-time.After(wait):
		}
	}
}

// sendItem takes a message a step on: to the server, then into the Sent
// mailbox. It returns an error to try again later.
func (a *App) sendItem(ctx context.Context, it mailout.Item) error {
	type found struct {
		acc    config.Account
		ok     bool
		engine backend.Engine
	}
	f := onMain(a, func() found {
		acc, ok := a.account(it.Account)
		return found{acc, ok, a.engine(it.Account)}
	})
	fail := func(err error, stuck bool) error {
		// The toast said Message sent, so the first failure to send says so.
		if !it.Sent && it.Err == "" {
			a.post(func() { a.sendFailed(it, err, stuck) })
		}
		it.Err, it.Stuck = errorText(err), stuck
		if err := a.outbox.Save(it); err != nil {
			log.Printf("outbox: %v", err)
		}
		return err
	}
	if !f.ok {
		return fail(errors.New(locales.ComposeAccountRemoved()), true)
	}
	if f.engine == nil {
		return errors.New("the account's engine is not running")
	}
	if !it.Sent {
		raw, err := a.outbox.Raw(it.ID)
		var kept []byte
		if err == nil {
			kept, err = a.outbox.Copy(it.ID)
		}
		if err != nil {
			return fail(err, true)
		}
		// Attachments get the time a slow line takes: 64 KB a second.
		sctx, cancel := context.WithTimeout(ctx, 5*time.Minute+time.Duration(len(raw)>>16)*time.Second)
		err = f.engine.Send(sctx, it.From, it.Rcpt, raw, kept)
		cancel()
		if err != nil {
			log.Printf("send %s: %v", it.ID, err)
			return fail(err, backend.Permanent(err))
		}
		it.Sent, it.Err, it.Stuck = true, "", false
		if err := a.outbox.Save(it); err != nil {
			log.Printf("outbox: %v", err)
		}
		if it.MessageID != "" {
			if err := os.RemoveAll(a.draftDir(it.MessageID)); err != nil {
				log.Printf("draft: %v", err)
			}
		}
		if it.Answers != 0 {
			if _, err := a.store.Enqueue(it.Account, []store.Op{{Message: it.Answers, Kind: store.OpFlag, Flag: store.Answered, Set: true, Due: time.Now()}}); err != nil {
				log.Printf("answered: %v", err)
			}
		}
	}
	copy, err := a.outbox.Copy(it.ID)
	if err == nil {
		actx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		err = f.engine.KeepSent(actx, copy)
		cancel()
	}
	if err != nil {
		log.Printf("sent copy %s: %v", it.ID, err)
		return fail(err, false)
	}
	f.engine.Kick()
	return a.outbox.Remove(it.ID)
}

// undoChoices are the seconds Settings offers a message sent to wait in
// the outbox, for the user to take it back.
var undoChoices = []int{5, 10, 20, 30}

// undoSend is how long a message waits in the outbox before it is sent.
func (a *App) undoSend() time.Duration {
	if !slices.Contains(undoChoices, a.settings.UndoSend) {
		return 5 * time.Second
	}
	return time.Duration(a.settings.UndoSend) * time.Second
}

// sendFailed tells that a message did not go: in a toast that stays, and
// in a notification when the window is not in front.
func (a *App) sendFailed(it mailout.Item, err error, stuck bool) {
	a.toast(func() ui.Toast {
		why := errorText(err)
		if !stuck {
			why = locales.SendWillRetry(why)
		}
		return ui.Toast{ID: "failed/" + it.ID, Title: locales.SendFailed(), Description: why, Type: "error",
			Timeout: -1, Action: locales.SendView(), OnAction: func() { a.nav.Set(navOutbox) }}
	})
	if a.win == nil || !a.win.IsFocused() {
		title := it.Subject
		if title == "" {
			title = locales.NoSubject()
		}
		a.showNotification(mygo.NotificationOptions{ID: navOutbox, Title: locales.SendFailed(), Body: title})
	}
}

// unsend takes a message back from the outbox before it is sent, and opens
// it again in a composer, as a draft.
func (a *App) unsend(id string) {
	go func() {
		cm := onMain(a, func() *composer { return a.unsent[id] })
		ok, err := true, error(nil)
		if cm == nil {
			cm, ok, err = a.outboxDraft(id)
		}
		var it mailout.Item
		if ok && err == nil {
			it, ok, err = a.outbox.Cancel(id)
		}
		if cm != nil && cm.discarding != nil {
			<-cm.discarding
		}
		unarchived := false
		if ok && err == nil && cm != nil && len(cm.archived.ops) > 0 {
			// The archive of the thread waited for the message.
			_, err = a.store.Undo(cm.archived.account, cm.archived.ops)
			cm.archived, unarchived = undoPart{}, err == nil
		}
		a.post(func() {
			delete(a.unsent, id)
			a.loadOutbox()
			switch {
			case err != nil:
				a.fail(func() string { return locales.SendCouldNotUndo(errorText(err)) })
			case !ok:
				a.fail(func() string { return locales.SendAlreadySent() })
			case cm != nil:
				a.dropReminder(it.MessageID)
				cm.sent, cm.dropped = false, false
				cm.seen = cm.state()
				// Sending deleted the server's copy.
				cm.localDirty, cm.serverDirty = true, true
				cm.focus = focusBody
				if unarchived && cm.archivedIn != 0 {
					// The thread is back where it was, open, as before the send.
					a.list.want = cm.thread
					a.list.opened.Set(cm.thread)
					a.openThread(cm.home, cm.thread, cm.archivedIn)
				}
				// A reply goes back below its thread, while it shows.
				if cm.thread != 0 && cm.thread == a.reader.thread.Peek() && a.inline.Peek() == nil {
					a.inline.Set(cm)
				} else {
					a.openComposer(cm)
				}
				a.keepDraft(cm)
			}
		})
	}()
}

// outboxDraft opens again the draft of a message in the outbox, before the
// outbox lets the message go: after a restart it is all that is left of
// the composer. False when the message is gone.
func (a *App) outboxDraft(id string) (*composer, bool, error) {
	it, err := a.outbox.Item(id)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil || it.MessageID == "" {
		return nil, err == nil, err
	}
	cm, err := a.loadDraft(store.Message{Account: it.Account, MessageID: it.MessageID})
	return cm, true, err
}

// loadOutbox reads the outbox again for the sidebar and its page.
func (a *App) loadOutbox() {
	go func() {
		items, err := a.outbox.List()
		if err != nil {
			log.Printf("outbox: %v", err)
		}
		a.post(func() {
			a.outgoing.Set(items)
			for id := range a.unsent {
				if !slices.ContainsFunc(items, func(it mailout.Item) bool { return it.ID == id }) {
					delete(a.unsent, id)
				}
			}
		})
	}()
}
