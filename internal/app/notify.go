package app

import (
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// Notifications of new mail: only of the Important tab, only of mail that
// arrived in the last day, as a new account's first sync or a mailbox
// synced again brings old mail in as new.
const (
	notifyRecent = 24 * time.Hour
	notifyMost   = 3 // more than that make one notification
)

// runNotifier tells of the mail the cache adds to inboxes after the
// message last, each time notifyKick says it changed.
func (a *App) runNotifier(last int64) {
	for range a.notifyKick {
		top, err := a.store.LastMessage()
		if err != nil || top <= last {
			continue
		}
		// Muted threads stay quiet. Found before the arrivals: a reload
		// archives their mail meanwhile, and what it hid is found no more.
		mutes := onMain(a, a.mutes)
		rules := onMain(a, func() []config.Rule { return slices.Clone(a.settings.Rules) })
		quiet := quietByRules(rules, a.ruleMatches(rules, last))
		for _, fs := range a.mutedMail(mutes, last) {
			for _, f := range fs {
				quiet[f.ID] = true
			}
		}
		got, err := a.store.Arrivals(last, 50)
		if err != nil {
			log.Printf("notify: %v", err)
			continue
		}
		// What came after top was not looked up: the next round tells of it.
		got = slices.DeleteFunc(got, func(m store.Arrival) bool { return quiet[m.ID] || m.ID > top })
		last = top
		a.post(func() { a.notify(got) })
	}
}

// kickNotifier wakes runNotifier without waiting.
func (a *App) kickNotifier() {
	select {
	case a.notifyKick <- struct{}{}:
	default:
	}
}

// notify shows the arrivals of Important, on the main thread.
func (a *App) notify(arrived []store.Arrival) {
	if a.settings.Quiet {
		return
	}
	categories := a.categories()
	var important []store.Arrival
	for _, m := range arrived {
		cat, ok := categories[m.From]
		if !ok {
			cat = m.Category()
		}
		if (cat == store.Important || a.settings.OneInbox) && time.Since(m.Date) < notifyRecent && !m.Date.Before(a.notifyFrom[m.Account]) {
			important = append(important, m)
		}
	}
	if len(important) == 0 || (a.win != nil && a.win.IsFocused()) {
		return
	}
	if len(important) > notifyMost {
		names := []string{}
		for _, m := range important {
			n := senderName(m)
			if len(names) < 3 && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		latest := important[0]
		log.Printf("notify: %d messages", len(important))
		a.showNotification(mygo.NotificationOptions{ID: notificationID(latest), Title: locales.NotifyNewMail(len(important)),
			Body: strings.Join(names, locales.NotifyNameSeparator())})
		return
	}
	for _, m := range important {
		log.Printf("notify: %s", notificationID(m))
		a.showNotification(mygo.NotificationOptions{ID: notificationID(m), Title: senderName(m), Body: subject(m.Subject)})
	}
}

func senderName(m store.Arrival) string {
	if m.Name != "" {
		return m.Name
	}
	return m.From
}

// notificationID names the thread a notification opens: it outlives the
// run that showed it.
func notificationID(m store.Arrival) string {
	return "thread/" + strconv.FormatInt(m.Mailbox, 10) + "/" + strconv.FormatInt(m.Thread, 10)
}

// OpenNotification opens the thread of a notification clicked.
func (a *App) OpenNotification(id string) {
	if id == navOutbox {
		a.nav.Set(navOutbox)
		return
	}
	parts := strings.Split(id, "/")
	if len(parts) != 3 || parts[0] != "thread" {
		return
	}
	mailbox, err1 := strconv.ParseInt(parts[1], 10, 64)
	thread, err2 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil {
		return
	}
	if _, ok := a.mailbox("m" + strconv.FormatInt(mailbox, 10)); !ok {
		// Fumi just started: reload shows it once the mailboxes are read.
		a.revealing = &[2]int64{mailbox, thread}
		return
	}
	a.reveal(mailbox, thread)
}

// reveal shows a thread of an inbox in Important, its row chosen and open.
func (a *App) reveal(mailbox, thread int64) {
	nav := "m" + strconv.FormatInt(mailbox, 10)
	b, ok := a.mailbox(nav)
	if !ok {
		return
	}
	if len(a.accounts.List) > 1 {
		nav = navUnified
	}
	a.choose(nav)
	l := &a.list
	if src := l.src.Peek(); src.query != "" || src.tab != store.Important {
		src.query, src.tab = "", store.Important
		l.show(src)
		a.typed.Set("")
		a.reload()
	}
	if slices.Contains(l.threads.Peek(), thread) {
		l.choose(thread)
	} else {
		l.want = thread
	}
	l.opened.Set(thread)
	a.openThread(b.Account, thread, b.ID)
}
