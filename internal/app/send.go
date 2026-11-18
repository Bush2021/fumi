package app

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/egoist/mygo"
	"github.com/emersion/go-imap/v2"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/imapsync"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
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
			if at, ok := retry[it.ID]; ok && time.Now().Before(at) {
				wait = min(wait, time.Until(at))
				continue
			}
			if err := a.sendItem(ctx, it); err != nil {
				tries[it.ID]++
				backoff := min(30*time.Second<<min(tries[it.ID]-1, 5), 15*time.Minute)
				retry[it.ID] = time.Now().Add(backoff)
				wait = min(wait, backoff)
			} else {
				delete(retry, it.ID)
				delete(tries, it.ID)
			}
		}
		a.update(a.loadOutbox)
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
		engine *imapsync.Engine
	}
	f := onMain(a, func() found {
		acc, ok := a.account(it.Account)
		return found{acc, ok, a.engine(it.Account)}
	})
	fail := func(err error, stuck bool) error {
		it.Err, it.Stuck = errorText(err), stuck
		if err := a.outbox.Save(it); err != nil {
			log.Printf("outbox: %v", err)
		}
		return err
	}
	if !f.ok {
		return fail(errors.New("这个账户已经移除了。"), true)
	}
	if !it.Sent {
		if f.acc.SMTP.Host == "" {
			return fail(errors.New("还不知道发信服务器：在设置里填写 SMTP 服务器。"), true)
		}
		raw, err := a.outbox.Raw(it.ID)
		if err != nil {
			return fail(err, true)
		}
		pw, err := mygo.Secrets.Get(f.acc.SecretKey())
		if err != nil {
			return fail(err, true)
		}
		sctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		err = mailout.Send(sctx, f.acc.SMTP, f.acc.Username, string(pw), it.From, it.Rcpt, raw)
		cancel()
		if err != nil {
			log.Printf("send %s: %v", it.ID, err)
			return fail(err, mailout.Permanent(err))
		}
		it.Sent, it.Err, it.Stuck = true, "", false
		if err := a.outbox.Save(it); err != nil {
			log.Printf("outbox: %v", err)
		}
		if it.Answers != 0 {
			if _, err := a.store.Enqueue(it.Account, []store.Op{{Message: it.Answers, Kind: store.OpFlag, Flag: store.Answered, Set: true, Due: time.Now()}}); err != nil {
				log.Printf("answered: %v", err)
			}
		}
		a.update(func() { a.toasts = append(a.toasts, toastSent(it)) })
	}
	if f.engine == nil {
		return errors.New("the account's engine is not running")
	}
	copy, err := a.outbox.Copy(it.ID)
	if err == nil {
		actx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		_, err = f.engine.Append(actx, store.RoleSent, copy, imap.FlagSeen)
		cancel()
	}
	if err != nil && !errors.Is(err, imapsync.ErrNoMailbox) {
		log.Printf("sent copy %s: %v", it.ID, err)
		return fail(err, false)
	}
	f.engine.Kick()
	return a.outbox.Remove(it.ID)
}

// loadOutbox reads the outbox again for the sidebar and its page.
func (a *App) loadOutbox() {
	go func() {
		items, err := a.outbox.List()
		if err != nil {
			log.Printf("outbox: %v", err)
		}
		a.update(func() { a.outgoing = items })
	}()
}
