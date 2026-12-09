package app

import (
	"context"
	"errors"
	"log"
	"maps"
	"slices"
	"strconv"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// snoozeName names the mailbox, made where there is none, that keeps the
// threads put away until later.
const snoozeName = "Snoozed"

// snoozeGrace is how long after its time a snoozed thread may take to show
// in the mailbox, as a move still to be made, before it is given up as
// moved elsewhere.
const snoozeGrace = 24 * time.Hour

// roleSnoozed stands for the Snoozed mailboxes, of no role, in a list of
// every account's.
const roleSnoozed = "snoozed"

func isSnooze(b store.Mailbox) bool { return b.Role == "" && b.Leaf() == snoozeName }

func (a *App) snoozeBox(account string) (store.Mailbox, bool) {
	return snoozeBoxOf(a.boxes.Peek()[account])
}

func snoozeBoxOf(boxes []store.Mailbox) (store.Mailbox, bool) {
	for _, b := range boxes {
		if isSnooze(b) && !b.NoSelect {
			return b, true
		}
	}
	return store.Mailbox{}, false
}

// snoozeTimes are the times the snooze menu offers: this evening, tomorrow
// morning, the weekend and next week, those still to come.
func snoozeTimes(now time.Time) []time.Time {
	y, m, d := now.Date()
	at := func(days, hour int) time.Time { return time.Date(y, m, d+days, hour, 0, 0, 0, now.Location()) }
	var out []time.Time
	if now.Hour() < 17 {
		out = append(out, at(0, 18))
	}
	out = append(out, at(1, 8))
	wd := now.Weekday()
	// On Friday tomorrow is the weekend already.
	if wd >= time.Monday && wd <= time.Thursday {
		out = append(out, at(int(time.Saturday-wd), 8))
	}
	// On Sunday tomorrow is next week already.
	if monday := (8 - int(wd)) % 7; monday != 1 {
		if monday == 0 {
			monday = 7
		}
		out = append(out, at(monday, 8))
	}
	return out
}

// snoozeMenu offers the times to put threads away until.
func (a *App) snoozeMenu(m *ui.Menu, threads []int64) {
	now := time.Now()
	for _, t := range snoozeTimes(now) {
		m.Item(scheduleText(t, now)).OnClick(func() { a.snooze(threads, t) })
	}
	m.Separator()
	m.Item(locales.PickDateTime()).OnClick(func() {
		q := &a.snoozeQ
		q.init()
		q.threads = threads
		q.when.Set(snoozeTimes(time.Now())[0])
		q.err.Set("")
		q.open.Set(true)
	})
}

// snoozing is the dialog that chooses when snoozed threads come back.
type snoozing struct {
	open    *ui.Signal[bool]
	threads []int64
	when    *ui.Signal[time.Time]
	err     *ui.Signal[string]
}

func (q *snoozing) init() {
	if q.open == nil {
		q.open, q.when, q.err = ui.NewSignal(false), ui.NewSignal(time.Time{}), ui.NewSignal("")
	}
}

func (a *App) snoozeDialog() {
	q := &a.snoozeQ
	q.init()
	ui.Dialog(q.open, func(ui.Element) {
		ui.Column().Style(s.Width(360), s.Gap(16)).Children(func() {
			ui.Text(locales.Snooze()).Style(dialogTitle)
			ui.Row().Style(s.Gap(12)).Children(func() {
				ui.Field(locales.Date(), func() {
					ui.DateInput(q.when).Key("snooze-day").Label(locales.Date())
				}).Style(s.Grow(1))
				ui.Field(locales.Time(), func() {
					ui.TimeInput(q.when).Key("snooze-time").Label(locales.Time())
				})
			})
			ui.Show(func() bool { return q.err.Get() != "" }, func() {
				ui.Text(q.err).Style(s.TextColor(s.Palette.Danger))
			})
			ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
				kit.Button(locales.Cancel()).OnClick(func() { q.open.Set(false) })
				ui.PrimaryButton(locales.Ok()).Key("snooze-ok").OnClick(func() {
					when := q.when.Peek()
					if !when.After(time.Now()) {
						q.err.Set(locales.SnoozePastTime())
						return
					}
					q.open.Set(false)
					a.snooze(q.threads, when)
				})
			})
		})
	})
}

// snooze puts threads away in the Snoozed mailbox of their accounts until
// a time, making that mailbox first where there is none.
func (a *App) snooze(threads []int64, until time.Time) {
	var missing []string
	for _, g := range a.groups(threads) {
		if _, ok := a.snoozeBox(g.account); !ok && !slices.Contains(missing, g.account) {
			missing = append(missing, g.account)
		}
	}
	if len(missing) == 0 {
		a.do(verbSnooze, threads, 0, false, until)
		return
	}
	engines := map[string]backend.Engine{}
	for _, account := range missing {
		engines[account] = a.engine(account)
	}
	go func() {
		made := map[string]store.Mailbox{}
		var errs []error
		for _, account := range missing {
			e := engines[account]
			if e == nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			err := e.CreateMailbox(ctx, 0, snoozeName)
			if err == nil {
				made[account], err = a.waitForSnoozeBox(ctx, account)
			}
			cancel()
			errs = append(errs, err)
		}
		err := errors.Join(errs...)
		a.post(func() {
			if err != nil {
				log.Printf("snooze: %v", err)
				a.fail(func() string { return locales.SnoozeCreateFailed(locales.ViewSnoozed(), errorText(err)) })
				return
			}
			boxes := maps.Clone(a.boxes.Peek())
			for account, b := range made {
				if _, ok := snoozeBoxOf(boxes[account]); !ok {
					boxes[account] = append(slices.Clone(boxes[account]), b)
				}
			}
			a.boxes.Set(boxes)
			a.do(verbSnooze, threads, 0, false, until)
		})
	}()
}

// waitForSnoozeBox waits for the mailbox an engine made to show in the
// cache, as the engine lists the mailboxes again.
func (a *App) waitForSnoozeBox(ctx context.Context, account string) (store.Mailbox, error) {
	for {
		boxes, err := a.store.Mailboxes(account)
		if err != nil {
			return store.Mailbox{}, err
		}
		if b, ok := snoozeBoxOf(boxes); ok {
			return b, nil
		}
		select {
		case <-ctx.Done():
			return store.Mailbox{}, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// snoozable keeps the ops of messages with a Message-ID: the wake-up finds
// them by it, so one without stays where it is.
func snoozable(ops []store.Op, targets []store.Target) []store.Op {
	ids := map[int64]bool{}
	for _, t := range targets {
		if t.MessageID != "" {
			ids[t.ID] = true
		}
	}
	return slices.DeleteFunc(ops, func(op store.Op) bool { return !ids[op.Message] })
}

// snoozeOf is the record of the messages of targets that ops move away.
func snoozeOf(account string, targets []store.Target, ops []store.Op, until time.Time) []config.Snooze {
	moved := map[int64]bool{}
	for _, op := range ops {
		moved[op.Message] = true
	}
	var ids []string
	for _, t := range targets {
		if moved[t.ID] && t.MessageID != "" && !slices.Contains(ids, t.MessageID) {
			ids = append(ids, t.MessageID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return []config.Snooze{{Account: account, MessageIDs: ids, Until: until}}
}

// dropSnoozes forgets the snoozes of the messages of freed, by account,
// which the user brought back early, and returns them.
func (a *App) dropSnoozes(freed map[string][]string) []config.Snooze {
	if len(freed) == 0 {
		return nil
	}
	var dropped []config.Snooze
	a.settings.Snoozed = slices.DeleteFunc(slices.Clone(a.settings.Snoozed), func(s config.Snooze) bool {
		if slices.ContainsFunc(s.MessageIDs, func(id string) bool { return slices.Contains(freed[s.Account], id) }) {
			dropped = append(dropped, s)
			return true
		}
		return false
	})
	if len(dropped) > 0 {
		a.saveSettings()
		a.scheduleWake()
	}
	return dropped
}

// snoozedUntil is when each thread of box, a Snoozed mailbox, comes back.
// It runs off the main thread.
func (a *App) snoozedUntil(box store.Mailbox, snoozed []config.Snooze) map[int64]time.Time {
	out := map[int64]time.Time{}
	for _, s := range snoozed {
		if s.Account != box.Account {
			continue
		}
		targets, err := a.store.WithMessageIDs(box.ID, s.MessageIDs)
		if err != nil {
			log.Printf("snooze: %v", err)
			continue
		}
		for _, t := range targets {
			if u, ok := out[t.Thread]; !ok || s.Until.Before(u) {
				out[t.Thread] = s.Until
			}
		}
	}
	return out
}

// scheduleWake reloads when the next snoozed thread or reminder is due,
// which brings it back.
func (a *App) scheduleWake() {
	if a.wakeTimer != nil {
		a.wakeTimer.Stop()
		a.wakeTimer = nil
	}
	var next time.Time
	var times []time.Time
	for _, s := range a.settings.Snoozed {
		times = append(times, s.Until)
	}
	for _, r := range a.settings.Reminders {
		if !r.Told {
			times = append(times, r.Due)
		}
	}
	for _, t := range times {
		if t.After(time.Now()) && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	if next.IsZero() {
		return
	}
	a.wakeTimer = time.AfterFunc(time.Until(next), func() { a.post(a.reload) })
}

// woken is a thread back from Snoozed, to tell of.
type woken struct {
	inbox, thread int64
	subject       string
}

// wakeSnoozed moves back to their inboxes, unread, the snoozed threads
// whose time came. It runs off the main thread.
func (a *App) wakeSnoozed(snoozed []config.Snooze, boxes map[string][]store.Mailbox, engines map[string]backend.Engine) {
	now := time.Now()
	var done []config.Snooze
	var back []woken
	a.passMu.Lock()
	defer a.passMu.Unlock()
	for _, s := range snoozed {
		if s.Until.After(now) {
			continue
		}
		box, ok := snoozeBoxOf(boxes[s.Account])
		i := slices.IndexFunc(boxes[s.Account], func(b store.Mailbox) bool { return b.Role == store.RoleInbox && !b.NoSelect })
		var targets []store.Target
		var err error
		if ok && i >= 0 {
			targets, err = a.store.WithMessageIDs(box.ID, s.MessageIDs)
		}
		if err != nil {
			log.Printf("snooze: %v", err)
			continue
		}
		if len(targets) == 0 {
			if now.Sub(s.Until) > snoozeGrace {
				done = append(done, s)
			}
			continue
		}
		inbox := boxes[s.Account][i]
		latest := targets[len(targets)-1]
		rows, _ := a.store.ThreadRows(s.Account, box.ID, []int64{latest.Thread})
		ops := []store.Op{{Message: latest.ID, Kind: store.OpFlag, Flag: store.Seen, Set: false, Due: now}}
		for _, t := range targets {
			ops = append(ops, store.Op{Message: t.ID, Kind: store.OpMove, Dest: inbox.ID, Due: now})
		}
		if _, err := a.store.Enqueue(s.Account, ops); err != nil {
			log.Printf("snooze: %v", err)
			continue
		}
		if e := engines[s.Account]; e != nil {
			e.Kick()
		}
		done = append(done, s)
		back = append(back, woken{inbox.ID, latest.Thread, rows[latest.Thread].Subject})
	}
	if len(done) == 0 {
		return
	}
	a.post(func() {
		a.settings.Snoozed = slices.DeleteFunc(slices.Clone(a.settings.Snoozed), func(s config.Snooze) bool {
			return slices.ContainsFunc(done, func(d config.Snooze) bool {
				return d.Account == s.Account && d.Until.Equal(s.Until) && slices.Equal(d.MessageIDs, s.MessageIDs)
			})
		})
		a.saveSettings()
		a.scheduleWake()
		for _, w := range back {
			if a.win != nil && a.win.IsFocused() {
				a.toast(func() ui.Toast { return ui.Toast{Title: locales.SnoozeBackWithSubject(subject(w.subject))} })
				continue
			}
			if !a.settings.Quiet {
				a.showNotification(mygo.NotificationOptions{ID: "thread/" + strconv.FormatInt(w.inbox, 10) + "/" + strconv.FormatInt(w.thread, 10),
					Title: locales.SnoozeBack(), Body: subject(w.subject)})
			}
		}
	})
}
