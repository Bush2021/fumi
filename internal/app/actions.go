package app

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// verb is what the user does to threads.
type verb int

const (
	verbRead verb = iota
	verbUnread
	verbStar
	verbArchive
	verbDelete
	verbMove
	verbJunk
	verbNotJunk
	verbSnooze
	verbUnsnooze
	verbMute
)

// undoWindow is how long a move waits before the engine makes it: as long
// as the toast offering to take it back shows.
const undoWindow = 6 * time.Second

// undoable is the last move, which Z or the toast takes back: the ops of
// each account it made.
type undoable struct {
	id    int
	parts []undoPart
	// snoozes are the snoozes an unsnooze dropped, which come back with
	// the threads.
	snoozes []config.Snooze
	muted   []config.Mute // the mutes the move made, which go with it
}

type undoPart struct {
	account string
	ops     []int64
}

var undoID int

// scope returns the account and the mailbox the list acts in, 0 for the
// results of a search; no account for a list of every account's.
func (a *App) scope() (string, int64) {
	src := a.list.source()
	if src.query != "" {
		return src.account, 0
	}
	return src.account, src.mailbox
}

// scopeOf returns the account and the mailbox the list acts in on a thread.
func (a *App) scopeOf(thread int64) (string, int64) {
	if o, ok := a.list.owners[thread]; ok {
		return o.account, o.mailbox
	}
	return a.scope()
}

// group is threads the list acts on in one account and mailbox.
type group struct {
	owner
	threads []int64
}

// groups splits threads by the account and the mailbox the list acts in.
func (a *App) groups(threads []int64) []group {
	var out []group
	for _, t := range threads {
		account, mailbox := a.scopeOf(t)
		o := owner{account, mailbox}
		i := slices.IndexFunc(out, func(g group) bool { return g.owner == o })
		if i < 0 {
			i = len(out)
			out = append(out, group{owner: o})
		}
		out[i].threads = append(out[i].threads, t)
	}
	return out
}

// pickedScope returns the account and the mailbox of the threads picked,
// false when they are of several accounts.
func (a *App) pickedScope() (string, int64, bool) {
	g := a.groups(a.picked())
	if len(g) != 1 {
		return "", 0, false
	}
	return g[0].account, g[0].mailbox, true
}

// roleBox returns an account's mailbox of a role.
func (a *App) roleBox(account, role string) (store.Mailbox, bool) {
	for _, b := range a.boxes.Get()[account] {
		if b.Role == role && !b.NoSelect {
			return b, true
		}
	}
	return store.Mailbox{}, false
}

// picked returns the threads an action acts on: those chosen, or the one
// open.
func (a *App) picked() []int64 {
	l := &a.list
	threads := l.threads.Get()
	if l.checked() {
		var out []int64
		for _, t := range threads {
			if l.picks.Has(t) {
				out = append(out, t)
			}
		}
		return out
	}
	if id := l.chosen.Get(); id != 0 && slices.Contains(threads, id) {
		return []int64{id}
	}
	if t := a.reader.thread.Get(); t != 0 {
		return []int64{t}
	}
	return nil
}

// menuThreads are the threads a row's context menu acts on: those
// checked when it is one of them, else its own.
func (a *App) menuThreads(id int64) []int64 {
	if a.list.checked() && a.list.picks.Has(id) {
		return a.picked()
	}
	return []int64{id}
}

// marks tells whether any of threads is unread, and any starred.
func (a *App) marks(threads []int64) (unread, starred bool) {
	r := &a.reader
	for _, t := range threads {
		if t == r.thread.Get() && r.loaded.Get() {
			for _, m := range r.msgs.Get() {
				unread = unread || m.Flags&store.Seen == 0
				starred = starred || m.Flags&store.Flagged != 0
			}
			continue
		}
		if row, ok := a.list.rows[t]; ok {
			unread, starred = unread || row.Get().Unread, starred || row.Get().Flagged
		}
	}
	return unread, starred
}

// can tells whether v applies to the threads picked.
func (a *App) can(v verb) bool { return a.canAll(v, a.groups(a.picked())) }

func (a *App) canAll(v verb, groups []group) bool {
	if len(groups) == 0 || (v == verbMove && len(groups) > 1) {
		return false
	}
	for _, g := range groups {
		if !a.canIn(v, g.account, g.mailbox) {
			return false
		}
	}
	return true
}

func (a *App) canIn(v verb, account string, mailbox int64) bool {
	if account == "" {
		return false
	}
	cur, _ := a.mailbox("m" + fmt.Sprint(mailbox))
	switch v {
	case verbArchive:
		b, ok := a.archiveBox(account)
		return ok && (mailbox == 0 || cur.ID != b.ID)
	case verbJunk:
		_, ok := a.roleBox(account, store.RoleJunk)
		return ok && cur.Role != store.RoleJunk
	case verbNotJunk:
		_, ok := a.roleBox(account, store.RoleInbox)
		return ok && cur.Role == store.RoleJunk
	case verbSnooze:
		_, ok := a.roleBox(account, store.RoleInbox)
		return ok && !isSnooze(cur) && !slices.Contains([]string{store.RoleTrash, store.RoleJunk, store.RoleDrafts, store.RoleSent}, cur.Role)
	case verbUnsnooze:
		_, ok := a.roleBox(account, store.RoleInbox)
		return ok && isSnooze(cur)
	case verbMute:
		_, ok := a.archiveBox(account)
		return ok
	case verbDelete:
		if cur.Role == store.RoleTrash {
			// Gmail empties its trash itself, and lets Fumi only move to it.
			acc, _ := a.account(account)
			return acc.Kind != config.KindGmail
		}
		_, ok := a.roleBox(account, store.RoleTrash)
		return ok
	}
	return true
}

// archiveBox is where an account's archive verb moves to: its Archive
// mailbox, or All Mail where archiving takes the inbox's label off, as in
// Gmail.
func (a *App) archiveBox(account string) (store.Mailbox, bool) {
	if b, ok := a.roleBox(account, store.RoleArchive); ok {
		return b, true
	}
	return a.roleBox(account, store.RoleAll)
}

// act does v to threads of the list; dest is the mailbox verbMove moves
// them to. A delete in the trash asks first, and deletes for good.
func (a *App) act(v verb, threads []int64, dest int64) { a.do(v, threads, dest, false, time.Time{}) }

// do does v to threads; until is when verbSnooze brings them back.
func (a *App) do(v verb, threads []int64, dest int64, confirmed bool, until time.Time) {
	a.doIn(v, a.groups(threads), dest, confirmed, until, true)
}

// doIn does v to threads of the accounts and mailboxes named. The list
// goes on to its next thread only when they are chosen there: listed.
func (a *App) doIn(v verb, groups []group, dest int64, confirmed bool, until time.Time, listed bool) {
	if len(groups) == 0 {
		return
	}
	if !a.canAll(v, groups) {
		return
	}
	var threads []int64
	for _, g := range groups {
		threads = append(threads, g.threads...)
	}
	type job struct {
		group
		dest    int64
		expunge bool
	}
	var jobs []job
	for _, g := range groups {
		j := job{group: g, dest: dest}
		cur, _ := a.mailbox("m" + fmt.Sprint(g.mailbox))
		switch v {
		case verbArchive, verbMute:
			b, _ := a.archiveBox(g.account)
			j.dest = b.ID
		case verbDelete:
			// Emptying the junk, which asked, deletes for good as the trash's
			// delete does.
			if cur.Role == store.RoleTrash || confirmed && cur.Role == store.RoleJunk {
				if !confirmed {
					a.askConfirm(threads, "")
					return
				}
				j.expunge = true
			} else {
				b, _ := a.roleBox(g.account, store.RoleTrash)
				j.dest = b.ID
			}
		case verbJunk:
			b, _ := a.roleBox(g.account, store.RoleJunk)
			j.dest = b.ID
		case verbNotJunk, verbUnsnooze:
			b, _ := a.roleBox(g.account, store.RoleInbox)
			j.dest = b.ID
		case verbSnooze:
			b, ok := a.snoozeBox(g.account)
			if !ok {
				return
			}
			j.dest = b.ID
		case verbMove:
			if dest == g.mailbox {
				return
			}
		}
		jobs = append(jobs, j)
	}
	moves := jobs[0].dest != 0 || jobs[0].expunge
	expunge := jobs[0].expunge
	if moves && listed {
		a.advance(threads)
	}
	now := time.Now()
	engines := map[string]backend.Engine{}
	for _, j := range jobs {
		engines[j.account] = a.engine(j.account)
	}
	go func() {
		var parts []undoPart
		var errs []error
		var snoozed []config.Snooze
		freed := map[string][]string{} // the Message-IDs an unsnooze moves, by account
		var muted []config.Mute
		for _, j := range jobs {
			targets, err := a.store.Targets(j.account, j.mailbox, j.threads)
			var ops []store.Op
			if err == nil {
				ops = opsFor(v, targets, j.mailbox, j.dest, j.expunge, now)
			}
			if v == verbSnooze {
				ops = snoozable(ops, targets)
				snoozed = append(snoozed, snoozeOf(j.account, targets, ops, until)...)
			}
			if v == verbUnsnooze {
				for _, t := range targets {
					freed[j.account] = append(freed[j.account], t.MessageID)
				}
			}
			if v == verbMute {
				muted = append(muted, muteOf(j.account, targets, now)...)
			}
			var ids []int64
			if err == nil && len(ops) > 0 {
				ids, err = a.store.Enqueue(j.account, ops)
			}
			errs = append(errs, err)
			if len(ids) > 0 {
				parts = append(parts, undoPart{j.account, ids})
			}
			if e := engines[j.account]; e != nil {
				e.Kick()
			}
		}
		err := errors.Join(errs...)
		a.post(func() {
			if err != nil {
				log.Printf("act: %v", err)
				a.fail(func() string { return locales.ActionsFailed(errorText(err)) })
			}
			if len(snoozed) > 0 {
				a.settings.Snoozed = append(a.settings.Snoozed, snoozed...)
				a.saveSettings()
				a.scheduleWake()
			}
			dropped := a.dropSnoozes(freed)
			if len(muted) > 0 {
				a.settings.Muted = append(slices.Clone(a.settings.Muted), muted...)
				a.saveSettings()
				// A muted thread already archived has nothing to take back.
				if len(parts) == 0 {
					n := len(threads)
					a.toast(func() ui.Toast { return ui.Toast{ID: "moved", Title: movedText(v, n, "")} })
				}
			}
			// With no window, as an action of a notification can find it,
			// nothing shows in time to take the move back.
			if !moves || expunge || len(parts) == 0 || a.c == nil {
				return
			}
			undoID++
			a.undo = undoable{undoID, parts, dropped, muted}
			u := a.undo
			n := len(threads)
			a.toast(func() ui.Toast {
				to := a.boxName(dest)
				if v == verbSnooze {
					to = scheduleText(until, now)
				}
				return ui.Toast{ID: "moved", Title: movedText(v, n, to),
					Timeout: undoWindow, Action: locales.Undo(), OnAction: func() { a.takeBack(u) },
					OnClose: func() {
						// Its time is over, and so is the move's wait.
						if a.undo.id == u.id {
							a.undo = undoable{}
						}
					}}
			})
		})
	}()
}

// opsFor makes the ops of v on the messages of threads a view shows.
func opsFor(v verb, targets []store.Target, mailbox, dest int64, expunge bool, now time.Time) []store.Op {
	var ops []store.Op
	flag := func(t store.Target, f store.Flags, set bool) {
		ops = append(ops, store.Op{Message: t.ID, Kind: store.OpFlag, Flag: f, Set: set, Due: now})
	}
	switch v {
	case verbRead:
		for _, t := range targets {
			if t.Flags&store.Seen == 0 {
				flag(t, store.Seen, true)
			}
		}
	case verbUnread:
		// The latest of each thread, which is enough to show it unread and
		// opens it when the thread does.
		for _, t := range latest(targets) {
			flag(t, store.Seen, false)
		}
	case verbStar:
		starred := slices.ContainsFunc(targets, func(t store.Target) bool { return t.Flags&store.Flagged != 0 })
		if starred {
			for _, t := range targets {
				if t.Flags&store.Flagged != 0 {
					flag(t, store.Flagged, false)
				}
			}
			break
		}
		for _, t := range latest(targets) {
			flag(t, store.Flagged, true)
		}
	default:
		due := now.Add(undoWindow)
		for _, t := range targets {
			switch {
			case expunge:
				ops = append(ops, store.Op{Message: t.ID, Kind: store.OpExpunge, Due: now})
			case t.Mailbox == dest:
			// A search archives what is in the inbox, and deletes what is
			// anywhere but the trash.
			case mailbox == 0 && (v == verbArchive || v == verbMute) && t.Role != store.RoleInbox:
			case v == verbSnooze && (t.Role == store.RoleSent || t.Role == store.RoleDrafts):
			default:
				ops = append(ops, store.Op{Message: t.ID, Kind: store.OpMove, Dest: dest, Due: due})
			}
		}
	}
	return ops
}

// latest returns the latest message of each thread of targets.
func latest(targets []store.Target) []store.Target {
	byThread := map[int64]store.Target{}
	var order []int64
	for _, t := range targets {
		if _, ok := byThread[t.Thread]; !ok {
			order = append(order, t.Thread)
		}
		byThread[t.Thread] = t
	}
	out := make([]store.Target, 0, len(order))
	for _, th := range order {
		out = append(out, byThread[th])
	}
	return out
}

func movedText(v verb, n int, to string) string {
	switch v {
	case verbArchive:
		return locales.ActionsArchived(n)
	case verbDelete:
		return locales.ActionsDeleted(n)
	case verbJunk:
		return locales.ActionsMarkedSpam(n)
	case verbNotJunk:
		return locales.ActionsNotSpam(n)
	case verbSnooze:
		return locales.ActionsSnoozed(n, to)
	case verbUnsnooze:
		return locales.ActionsNotSpam(n)
	case verbMute:
		return locales.ActionsMuted(n)
	}
	return locales.ActionsMoved(n, to)
}

func (a *App) boxName(id int64) string {
	b, ok := a.mailbox("m" + fmt.Sprint(id))
	if !ok {
		return ""
	}
	return mailboxName(b)
}

// takeBack undoes a move the engine has not made yet.
func (a *App) takeBack(u undoable) {
	if len(u.parts) == 0 {
		return
	}
	if a.undo.id == u.id {
		a.undo = undoable{}
	}
	a.closeToast("moved")
	if len(u.snoozes) > 0 {
		a.settings.Snoozed = append(slices.Clone(a.settings.Snoozed), u.snoozes...)
		a.saveSettings()
		a.scheduleWake()
	}
	if len(u.muted) > 0 {
		a.settings.Muted = slices.DeleteFunc(slices.Clone(a.settings.Muted), func(m config.Mute) bool {
			return slices.ContainsFunc(u.muted, func(d config.Mute) bool { return sameMute(d, m) })
		})
		a.saveSettings()
	}
	go func() {
		var errs []error
		short := false
		for _, p := range u.parts {
			n, err := a.store.Undo(p.account, p.ops)
			errs = append(errs, err)
			short = short || n < len(p.ops)
		}
		err := errors.Join(errs...)
		a.post(func() {
			switch {
			case err != nil:
				a.fail(func() string { return locales.ActionsUndoFailed(errorText(err)) })
			case short:
				a.fail(func() string { return locales.ActionsUndoTooLate() })
			}
		})
	}()
}

// advance chooses the thread after those that leave the list, or the one
// before them, for the reader to show once they are gone.
func (a *App) advance(threads []int64) {
	l := &a.list
	shown := l.threads.Peek()
	gone := map[int64]bool{}
	last, first := -1, len(shown)
	for i, t := range shown {
		if slices.Contains(threads, t) {
			gone[t] = true
			last, first = max(last, i), min(first, i)
		}
	}
	var next int64
	older := func() {
		for i := last + 1; i < len(shown) && next == 0; i++ {
			if !gone[shown[i]] {
				next = shown[i]
			}
		}
	}
	newer := func() {
		for i := first - 1; i >= 0 && next == 0; i-- {
			if !gone[shown[i]] {
				next = shown[i]
			}
		}
	}
	// [ goes to the newer thread, the rest to the older, as Apple Mail.
	if l.newer {
		newer()
		older()
	} else {
		older()
		newer()
	}
	// The rows go now, rather than when the cache's change reloads them, so
	// that the row chosen is the one the list shows there.
	l.threads.Set(slices.DeleteFunc(slices.Clone(shown), func(t int64) bool { return gone[t] }))
	switch open := l.opened.Peek(); {
	case open != 0 && !gone[open] && slices.Contains(l.threads.Peek(), open):
		// The thread open stays: the threads leaving were others.
		l.choose(open)
		return
	case open == 0 || !slices.Contains(threads, open) && !gone[open]:
		l.choose(0)
		return
	}
	l.choose(next)
	if next == 0 {
		l.opened.Set(0)
		a.reader.close()
	}
}

// markRead marks the messages of a thread the reader opens read.
func (a *App) markRead(account string, thread, mailbox int64) {
	targets, err := a.store.Targets(account, mailbox, []int64{thread})
	if err != nil {
		log.Printf("read: %v", err)
		return
	}
	ops := opsFor(verbRead, targets, mailbox, 0, false, time.Now())
	if len(ops) == 0 {
		return
	}
	if _, err := a.store.Enqueue(account, ops); err != nil {
		log.Printf("read: %v", err)
		return
	}
	a.post(func() {
		if e := a.engine(account); e != nil {
			e.Kick()
		}
	})
}

// markAllRead marks read every thread the list shows: those of the tab
// shown of an inbox, or a search's results.
func (a *App) markAllRead() {
	a.act(verbRead, slices.Clone(a.list.threads.Peek()), 0)
}

// markMailboxRead marks read every message of a mailbox, as its menu in
// the sidebar asks.
func (a *App) markMailboxRead(b store.Mailbox) {
	e := a.engine(b.Account)
	go func() {
		threads, err := a.store.Threads(b.ID)
		var targets []store.Target
		if err == nil && len(threads) > 0 {
			targets, err = a.store.Targets(b.Account, b.ID, threads)
		}
		if ops := opsFor(verbRead, targets, b.ID, 0, false, time.Now()); err == nil && len(ops) > 0 {
			_, err = a.store.Enqueue(b.Account, ops)
		}
		a.post(func() {
			if err != nil {
				log.Printf("read all: %v", err)
				a.fail(func() string { return locales.ActionsMarkAllReadFailed(errorText(err)) })
				return
			}
			if e != nil {
				e.Kick()
			}
		})
	}()
}

// confirmation is the question a delete for good asks.
type confirmation struct {
	open    *ui.Signal[bool]
	threads []int64
	box     string // the name of the mailbox emptied, if it is
}

// shown is whether the question shows.
func (f *confirmation) shown() *ui.Signal[bool] {
	if f.open == nil {
		f.open = ui.NewSignal(false)
	}
	return f.open
}

// askConfirm asks before threads are deleted for good; box names the
// mailbox emptied, if it is.
func (a *App) askConfirm(threads []int64, box string) {
	f := &a.confirm
	f.threads, f.box = threads, box
	f.shown().Set(true)
}

func (a *App) confirmDialog() {
	f := &a.confirm
	// The panel is made as it opens, after askConfirm set the threads.
	title := func() string {
		if f.box != "" {
			return locales.ActionsEmptyTitle(f.box)
		}
		return locales.ActionsDeleteForeverTitle(max(len(f.threads), 1))
	}
	ui.AlertDialog(f.shown(), title, locales.ActionsDeleteForeverBody(),
		ui.AlertButton{Label: locales.Cancel()},
		ui.AlertButton{Label: locales.ActionsDeleteForever(), OnClick: func() {
			threads := f.threads
			f.threads, f.box = nil, ""
			a.do(verbDelete, threads, 0, true, time.Time{})
		}})
}

// shortcuts are Gmail's single keys, which step aside while a field types.
func (a *App) shortcuts() {
	c := ui.Current()
	l := &a.list
	off := func() bool { return a.nav.Peek() == navSettings || len(a.accounts.List) == 0 }
	key := func(mods ui.Modifiers, k ui.Key, fn func()) {
		ui.Shortcut(mods, k, func() {
			if !off() && !c.FocusTakesText() {
				fn()
			}
		})
	}
	// Ctrl+K in the text of a reply makes a link.
	ui.Shortcut(ui.Cmd, ui.KeyK, func() {
		if cm := a.inline.Peek(); !off() && (cm == nil || !cm.bodyFocused()) {
			a.openPalette(false)
		}
	})
	// The desktop's keys for a new message and for checking mail, as
	// Outlook's and Thunderbird's.
	ui.Shortcut(ui.Cmd, ui.KeyN, func() {
		if !off() {
			a.compose()
		}
	})
	ui.Shortcut(0, ui.KeyF5, func() {
		if !off() {
			a.refresh()
		}
	})
	// * then A or N checks every thread or none, as in Gmail.
	starred := func() bool {
		on := !a.starAt.IsZero() && c.Now().Sub(a.starAt) < 2*time.Second
		a.starAt = time.Time{}
		return on
	}
	key(ui.Shift, ui.Key8, func() { a.starAt = c.Now() })
	// G then a letter goes to a mailbox, as in Gmail: I the inbox, S
	// Starred, B Snoozed, T Sent, D Drafts and A the archive.
	went := func() bool {
		on := !a.goAt.IsZero() && c.Now().Sub(a.goAt) < 2*time.Second
		a.goAt = time.Time{}
		return on
	}
	key(0, ui.KeyG, func() { a.goAt = c.Now() })
	for k, role := range map[ui.Key]string{ui.KeyI: store.RoleInbox, ui.KeyB: roleSnoozed, ui.KeyT: store.RoleSent, ui.KeyD: store.RoleDrafts} {
		key(0, k, func() {
			if went() {
				a.goTo(role)
			}
		})
	}
	key(0, ui.KeyA, func() {
		switch {
		case went():
			a.goTo(store.RoleArchive)
		case starred():
			l.checkAll(true)
		default:
			a.reply(replyAll)
		}
	})
	key(0, ui.KeyN, func() {
		if starred() {
			l.checkAll(false)
		} else {
			a.stepMessage(1)
		}
	})
	key(0, ui.KeyJ, func() { a.step(1) })
	key(0, ui.KeyK, func() { a.step(-1) })
	key(0, ui.KeyX, func() {
		if id := l.chosen.Peek(); id != 0 {
			l.check(id, !(l.checked() && l.picks.Has(id)), false)
		}
	})
	key(0, ui.KeyO, func() {
		// Opens again the thread U closed.
		if a.reader.thread.Peek() == 0 {
			l.opened.Set(0)
		}
	})
	key(0, ui.KeyU, a.closeThread)
	key(0, ui.KeyP, func() { a.stepMessage(-1) })
	key(0, ui.KeySemicolon, func() {
		for _, m := range a.reader.msgs.Peek() {
			a.reader.open.Add(m.ID)
		}
	})
	key(ui.Shift, ui.KeySemicolon, func() { a.reader.open.Clear() })
	key(0, ui.KeyBracketRight, func() { a.act(verbArchive, a.picked(), 0) })
	key(0, ui.KeyBracketLeft, func() {
		l.newer = true
		a.act(verbArchive, a.picked(), 0)
		l.newer = false
	})
	key(ui.Shift, ui.KeySlash, func() { a.openPalette(false) })
	key(ui.Shift, ui.KeyR, func() { a.replyApart(replyOne) })
	key(ui.Shift, ui.KeyA, func() { a.replyApart(replyAll) })
	key(ui.Shift, ui.KeyF, func() { a.replyApart(forward) })
	key(0, ui.KeyE, func() { a.act(verbArchive, a.picked(), 0) })
	key(ui.Shift, ui.Key3, func() { a.act(verbDelete, a.picked(), 0) })
	key(0, ui.KeyDelete, func() { a.act(verbDelete, a.picked(), 0) })
	key(0, ui.KeyS, func() {
		if went() {
			a.goTo(store.RoleFlagged)
		} else {
			a.act(verbStar, a.picked(), 0)
		}
	})
	key(0, ui.KeyM, func() { a.act(verbMute, a.picked(), 0) })
	key(ui.Shift, ui.Key1, func() {
		if a.can(verbNotJunk) {
			a.act(verbNotJunk, a.picked(), 0)
		} else {
			a.act(verbJunk, a.picked(), 0)
		}
	})
	key(ui.Shift, ui.KeyI, func() { a.act(verbRead, a.picked(), 0) })
	key(ui.Shift, ui.KeyU, func() { a.act(verbUnread, a.picked(), 0) })
	key(0, ui.KeyV, func() {
		if len(a.picked()) > 0 {
			a.openPalette(true)
		}
	})
	key(0, ui.KeyZ, func() { a.takeBack(a.undo) })
	key(0, ui.KeyC, a.compose)
	key(0, ui.KeyR, func() { a.reply(replyOne) })
	key(0, ui.KeyF, func() { a.reply(forward) })
	key(0, ui.KeySlash, func() { a.searchField.Focus() })
	key(0, ui.KeyEscape, func() { l.checkAll(false) })
	// Ctrl+C copies the subjects of the threads chosen, Ctrl+Shift+C what
	// their rows say, as Explorer copies names and details. Text chosen
	// takes the keys, and copies itself.
	key(ui.Cmd, ui.KeyC, func() { a.copyThreads(a.picked(), false) })
	key(ui.Cmd|ui.Shift, ui.KeyC, func() { a.copyThreads(a.picked(), true) })
}

// step chooses the thread d rows below the one chosen, above for d below
// zero, which opens it.
func (a *App) step(d int) {
	l := &a.list
	threads := l.threads.Peek()
	if len(threads) == 0 {
		return
	}
	i := slices.Index(threads, l.chosen.Peek())
	if i < 0 {
		i = 0
	} else {
		i = min(max(i+d, 0), len(threads)-1)
	}
	l.choose(threads[i])
	if l.view != nil {
		l.view.ScrollTo(i, 0)
	}
}

// goTo shows the mailbox of a role of the account the list shows, or the
// list of every account's when it shows theirs or the account has none.
func (a *App) goTo(role string) {
	if a.list.src.Peek().query != "" {
		a.endSearch()
	}
	if account := a.list.src.Peek().account; account != "" {
		if b, ok := unifiedBox(a.boxes.Peek()[account], role); ok {
			a.choose("m" + strconv.FormatInt(b.ID, 10))
			return
		}
	}
	if len(a.accounts.List) > 1 {
		a.choose(navAll + role)
	}
}

// marked is whether any of the threads picked is unread, and any starred.
type marked struct{ unread, starred bool }

// actionButtons are the actions on the threads picked, as icons.
func (a *App) actionButtons() {
	threads := ui.NewMemoFunc(a.picked, slices.Equal)
	can := func(v verb) func() bool {
		return func() bool { return a.canAll(v, a.groups(threads.Get())) }
	}
	marks := ui.NewMemo(func() marked {
		unread, starred := a.marks(threads.Get())
		return marked{unread, starred}
	})
	do := func(v verb) func() { return func() { a.act(v, threads.Peek(), 0) } }
	button := func(v verb, key string, icon *ui.SVG, label, shortcut string) {
		ui.Show(can(v), func() {
			kit.IconButton(key, icon, label, locales.ActionsShortcut(label, shortcut)).OnClick(do(v))
		})
	}
	ui.Row().Style(s.Gap(2), s.Align(s.Center)).Children(func() {
		button(verbArchive, "archive", iconArchive, locales.Archive(), "E")
		button(verbDelete, "delete", iconTrash, locales.Delete(), "#")
		button(verbJunk, "junk", iconJunk, locales.ReportSpam(), "!")
		button(verbNotJunk, "not-junk", iconInbox, locales.NotSpam(), "!")
		ui.Show(func() bool { return marks.Get().unread }, func() {
			kit.IconButton("read", iconMailOpen, locales.MarkRead(), locales.ActionsShortcut(locales.MarkRead(), "Shift+I")).OnClick(do(verbRead))
		}, func() {
			kit.IconButton("read", iconMail, locales.MarkUnread(), locales.ActionsShortcut(locales.MarkUnread(), "Shift+U")).OnClick(do(verbUnread))
		})
		ui.Show(func() bool { return marks.Get().starred }, func() {
			kit.IconButton("star", iconStarred, locales.Unstar(), locales.ActionsShortcut(locales.Unstar(), "S")).OnClick(do(verbStar))
		}, func() {
			kit.IconButton("star", iconStar, locales.Star(), locales.ActionsShortcut(locales.Star(), "S")).OnClick(do(verbStar))
		})
		ui.Show(can(verbMove), func() {
			kit.IconButton("move", iconFolderInput, locales.MoveTo(), locales.ActionsShortcut(locales.MoveTo(), "V")).OnClick(func() { a.openPalette(true) })
		})
		ui.Show(can(verbUnsnooze), func() {
			kit.IconButton("unsnooze", iconInbox, locales.Unsnooze(), "").OnClick(do(verbUnsnooze))
		})
		ui.Show(can(verbSnooze), func() {
			kit.IconButton("snooze", iconClock, locales.Snooze(), locales.Snooze()).Menu(func(m *ui.Menu) { a.snoozeMenu(m, threads.Peek()) })
		})
	})
}

// rowMenu is the context menu of a row of the list, which acts on
// threads.
func (a *App) rowMenu(m *ui.Menu, threads []int64) {
	groups := a.groups(threads)
	can := func(v verb) bool { return a.canAll(v, groups) }
	do := func(v verb) func() { return func() { a.act(v, threads, 0) } }
	// Each item says how many conversations it acts on, when several are
	// chosen, as Explorer's do.
	n := len(threads)
	label := func(one string, several func(int) string) string {
		if n > 1 {
			return several(n)
		}
		return one
	}
	if len(threads) == 1 {
		id := threads[0]
		for _, r := range []struct {
			label string
			mods  ui.Modifiers
			key   ui.Key
			kind  replyKind
		}{{locales.Reply(), 0, ui.KeyR, replyOne}, {locales.ReplyAll(), 0, ui.KeyA, replyAll}, {locales.Forward(), 0, ui.KeyF, forward}} {
			m.Item(r.label).Shortcut(r.mods, r.key).OnClick(func() { a.replyTo(id, r.kind) })
		}
		m.Item(locales.ViewOpenApart()).Shortcut(0, ui.KeyEnter).OnClick(func() { a.openApart(id) })
		if row := a.list.rowOf(id); row.From != "" {
			m.Item(locales.ActionsFindFrom(row.FromName)).OnClick(func() { a.search("from:" + row.From) })
		}
		m.Separator()
	}
	m.Item(label(locales.Archive(), locales.MenuArchive)).Shortcut(0, ui.KeyE).Disabled(!can(verbArchive)).OnClick(do(verbArchive))
	m.Item(label(locales.Delete(), locales.MenuDelete)).Shortcut(0, ui.KeyDelete).Disabled(!can(verbDelete)).OnClick(do(verbDelete))
	if can(verbNotJunk) {
		m.Item(label(locales.NotSpam(), locales.MenuNotSpam)).Shortcut(ui.Shift, ui.Key1).OnClick(do(verbNotJunk))
	} else {
		m.Item(label(locales.ReportSpam(), locales.MenuReportSpam)).Shortcut(ui.Shift, ui.Key1).Disabled(!can(verbJunk)).OnClick(do(verbJunk))
	}
	m.Separator()
	unread, starred := a.marks(threads)
	if unread {
		m.Item(label(locales.MarkRead(), locales.MenuMarkRead)).Shortcut(ui.Shift, ui.KeyI).OnClick(do(verbRead))
	} else {
		m.Item(label(locales.MarkUnread(), locales.MenuMarkUnread)).Shortcut(ui.Shift, ui.KeyU).OnClick(do(verbUnread))
	}
	star := label(locales.Star(), locales.MenuStar)
	if starred {
		star = label(locales.Unstar(), locales.MenuUnstar)
	}
	m.Item(star).Shortcut(0, ui.KeyS).OnClick(do(verbStar))
	m.Item(label(locales.Mute(), locales.MenuMute)).Shortcut(0, ui.KeyM).Disabled(!can(verbMute)).OnClick(do(verbMute))
	account, mailbox, one := "", int64(0), len(groups) == 1
	if one {
		account, mailbox = groups[0].account, groups[0].mailbox
	}
	m.Submenu(locales.MoveTo(), func(m *ui.Menu) {
		if !one {
			return
		}
		for _, b := range sorted(a.boxes.Peek()[account]) {
			if b.NoSelect || b.ID == mailbox {
				continue
			}
			m.Item(boxPath(b)).OnClick(func() { a.act(verbMove, threads, b.ID) })
		}
	})
	if can(verbUnsnooze) {
		m.Item(locales.Unsnooze()).OnClick(do(verbUnsnooze))
	} else {
		m.Submenu(locales.Snooze(), func(m *ui.Menu) {
			if can(verbSnooze) {
				a.snoozeMenu(m, threads)
			}
		})
	}
	a.categoryMenu(m, threads)
	m.Separator()
	a.copyMenu(m, threads)
}
