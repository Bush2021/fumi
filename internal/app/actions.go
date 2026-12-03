package app

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	kit "github.com/Bush2021/mygo-kit"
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
)

// undoWindow is how long a move waits before the engine makes it: as long
// as the toast offering to take it back shows.
const undoWindow = 6 * time.Second

// undoable is the last move, which Z or the toast takes back: the ops of
// each account it made.
type undoable struct {
	id    int
	parts []undoPart
}

type undoPart struct {
	account string
	ops     []int64
}

var undoID int

// scope returns the account and the mailbox the list acts in, 0 for the
// results of a search; no account for a list of every account's.
func (a *App) scope() (string, int64) {
	l := &a.list
	if l.query != "" {
		return l.account, 0
	}
	return l.account, l.mailbox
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
	for _, b := range a.boxes[account] {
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
	if l.checked() {
		var out []int64
		for _, t := range l.threads {
			if l.picks.Has(t) {
				out = append(out, t)
			}
		}
		return out
	}
	if l.chosen >= 0 && l.chosen < len(l.threads) {
		return []int64{l.threads[l.chosen]}
	}
	if a.reader.thread != 0 {
		return []int64{a.reader.thread}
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
		if t == r.thread && r.loaded {
			for _, m := range r.msgs {
				unread = unread || m.Flags&store.Seen == 0
				starred = starred || m.Flags&store.Flagged != 0
			}
			continue
		}
		row := a.list.rows[t]
		unread, starred = unread || row.Unread, starred || row.Flagged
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
	groups := a.groups(threads)
	if len(groups) == 0 {
		return
	}
	if !a.canAll(v, groups) {
		return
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
		case verbArchive:
			b, _ := a.archiveBox(g.account)
			j.dest = b.ID
		case verbDelete:
			// Emptying the junk, which asked, deletes for good as the trash's
			// delete does.
			if cur.Role == store.RoleTrash || confirmed && cur.Role == store.RoleJunk {
				if !confirmed {
					a.confirm = confirmation{open: true, threads: threads}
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
		case verbNotJunk:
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
	if moves {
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
		a.update(func() {
			if err != nil {
				log.Printf("act: %v", err)
				a.fail(func() string { return locales.ActionsFailed(errorText(err)) })
			}
			if len(snoozed) > 0 {
				a.settings.Snoozed = append(a.settings.Snoozed, snoozed...)
				a.saveSettings()
				a.scheduleWake()
			}
			if !moves || expunge || len(parts) == 0 {
				return
			}
			undoID++
			a.undo = undoable{undoID, parts}
			u := a.undo
			n := len(threads)
			a.toasts = append(a.toasts, func() ui.Toast {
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
			case mailbox == 0 && v == verbArchive && t.Role != store.RoleInbox:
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
	a.closing = append(a.closing, "moved")
	go func() {
		var errs []error
		short := false
		for _, p := range u.parts {
			n, err := a.store.Undo(p.account, p.ops)
			errs = append(errs, err)
			short = short || n < len(p.ops)
		}
		err := errors.Join(errs...)
		a.update(func() {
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
	gone := map[int64]bool{}
	last, first := -1, len(l.threads)
	for i, t := range l.threads {
		if slices.Contains(threads, t) {
			gone[t] = true
			last, first = max(last, i), min(first, i)
		}
	}
	var next int64
	older := func() {
		for i := last + 1; i < len(l.threads) && next == 0; i++ {
			if !gone[l.threads[i]] {
				next = l.threads[i]
			}
		}
	}
	newer := func() {
		for i := first - 1; i >= 0 && next == 0; i-- {
			if !gone[l.threads[i]] {
				next = l.threads[i]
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
	l.threads = slices.DeleteFunc(slices.Clone(l.threads), func(t int64) bool { return gone[t] })
	switch open := l.opened; {
	case open != 0 && !gone[open] && slices.Contains(l.threads, open):
		// The thread open stays: the threads leaving were others.
		l.choose(slices.Index(l.threads, open))
		return
	case open == 0 || !slices.Contains(threads, open) && !gone[open]:
		l.choose(-1)
		return
	}
	l.choose(slices.Index(l.threads, next))
	if next == 0 {
		l.opened = 0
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
	a.act(verbRead, slices.Clone(a.list.threads), 0)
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
		a.update(func() {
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
	open    bool
	threads []int64
	box     string // the name of the mailbox emptied, if it is
}

func (a *App) confirmDialog(c *ui.Context) {
	f := &a.confirm
	if !f.open {
		return
	}
	n := len(f.threads)
	title := locales.ActionsDeleteForeverTitle(max(n, 1))
	if f.box != "" {
		title = locales.ActionsEmptyTitle(f.box)
	}
	switch ui.AlertDialog(c, &f.open, title, locales.ActionsDeleteForeverBody(), locales.Cancel(), locales.ActionsDeleteForever()) {
	case 1:
		threads := f.threads
		*f = confirmation{}
		a.do(verbDelete, threads, 0, true, time.Time{})
	case 0, ui.AlertDismissed:
		*f = confirmation{}
	}
}

// shortcuts are Gmail's single keys, which step aside while a field types.
func (a *App) shortcuts(c *ui.Context) {
	if a.nav == navSettings || len(a.accounts.List) == 0 {
		return
	}
	// Ctrl+K in the text of a reply makes a link.
	if (a.inline == nil || !a.inline.body.Focused(c)) && c.Shortcut(ui.Cmd, ui.KeyK) {
		a.openPalette(false)
	}
	if c.FocusTakesText() {
		return
	}
	l := &a.list
	step := func(d int) {
		if len(l.threads) == 0 {
			return
		}
		i := min(max(l.chosen+d, 0), len(l.threads)-1)
		if l.chosen < 0 {
			i = 0
		}
		l.choose(i)
		l.state.ScrollIntoView(i)
	}
	// * then A or N checks every thread or none, as in Gmail.
	if c.Shortcut(ui.Shift, ui.Key8) {
		a.starAt = c.Now()
		return
	}
	if !a.starAt.IsZero() && c.Now().Sub(a.starAt) < 2*time.Second {
		switch {
		case c.Shortcut(0, ui.KeyA):
			a.starAt = time.Time{}
			l.checkAll(true)
			return
		case c.Shortcut(0, ui.KeyN):
			a.starAt = time.Time{}
			l.checkAll(false)
			return
		}
	}
	switch {
	case c.Shortcut(0, ui.KeyJ):
		step(1)
	case c.Shortcut(0, ui.KeyK):
		step(-1)
	case c.Shortcut(0, ui.KeyX):
		if l.chosen >= 0 && l.chosen < len(l.threads) {
			id := l.threads[l.chosen]
			l.check(id, !(l.checked() && l.picks.Has(id)), false)
		}
	case c.Shortcut(0, ui.KeyO):
		// Opens again the thread U closed.
		if a.reader.thread == 0 {
			l.opened = 0
		}
	case c.Shortcut(0, ui.KeyU):
		a.closeThread()
	case c.Shortcut(0, ui.KeyN):
		a.stepMessage(1)
	case c.Shortcut(0, ui.KeyP):
		a.stepMessage(-1)
	case c.Shortcut(0, ui.KeySemicolon):
		for _, m := range a.reader.msgs {
			a.reader.open[m.ID] = true
		}
	case c.Shortcut(ui.Shift, ui.KeySemicolon):
		clear(a.reader.open)
	case c.Shortcut(0, ui.KeyBracketRight):
		a.act(verbArchive, a.picked(), 0)
	case c.Shortcut(0, ui.KeyBracketLeft):
		l.newer = true
		a.act(verbArchive, a.picked(), 0)
		l.newer = false
	case c.Shortcut(ui.Shift, ui.KeySlash):
		a.openPalette(false)
	case c.Shortcut(ui.Shift, ui.KeyR):
		a.replyApart(replyOne)
	case c.Shortcut(ui.Shift, ui.KeyA):
		a.replyApart(replyAll)
	case c.Shortcut(ui.Shift, ui.KeyF):
		a.replyApart(forward)
	case c.Shortcut(0, ui.KeyE):
		a.act(verbArchive, a.picked(), 0)
	case c.Shortcut(ui.Shift, ui.Key3), c.Shortcut(0, ui.KeyDelete):
		a.act(verbDelete, a.picked(), 0)
	case c.Shortcut(0, ui.KeyS):
		a.act(verbStar, a.picked(), 0)
	case c.Shortcut(ui.Shift, ui.Key1):
		if a.can(verbNotJunk) {
			a.act(verbNotJunk, a.picked(), 0)
		} else {
			a.act(verbJunk, a.picked(), 0)
		}
	case c.Shortcut(ui.Shift, ui.KeyI):
		a.act(verbRead, a.picked(), 0)
	case c.Shortcut(ui.Shift, ui.KeyU):
		a.act(verbUnread, a.picked(), 0)
	case c.Shortcut(0, ui.KeyV):
		if len(a.picked()) > 0 {
			a.openPalette(true)
		}
	case c.Shortcut(0, ui.KeyZ):
		a.takeBack(a.undo)
	case c.Shortcut(0, ui.KeyC):
		a.compose()
	case c.Shortcut(0, ui.KeyR):
		a.reply(replyOne)
	case c.Shortcut(0, ui.KeyA):
		a.reply(replyAll)
	case c.Shortcut(0, ui.KeyF):
		a.reply(forward)
	case c.Shortcut(0, ui.KeySlash):
		a.searchField.Focus(c)
	case c.Shortcut(0, ui.KeyEscape):
		l.checkAll(false)
	}
}

// actionButtons are the actions on the threads picked, as icons.
func (a *App) actionButtons(c *ui.Context) {
	threads := a.picked()
	groups := a.groups(threads)
	can := func(v verb) bool { return a.canAll(v, groups) }
	unread, starred := a.marks(threads)
	ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
		if can(verbArchive) && kit.IconButton(c, "archive", iconArchive, locales.Archive(), locales.ActionsShortcut(locales.Archive(), "E")).Clicked() {
			a.act(verbArchive, threads, 0)
		}
		if can(verbDelete) && kit.IconButton(c, "delete", iconTrash, locales.Delete(), locales.ActionsShortcut(locales.Delete(), "#")).Clicked() {
			a.act(verbDelete, threads, 0)
		}
		if can(verbJunk) && kit.IconButton(c, "junk", iconJunk, locales.ReportSpam(), locales.ActionsShortcut(locales.ReportSpam(), "!")).Clicked() {
			a.act(verbJunk, threads, 0)
		}
		if can(verbNotJunk) && kit.IconButton(c, "not-junk", iconInbox, locales.NotSpam(), locales.ActionsShortcut(locales.NotSpam(), "!")).Clicked() {
			a.act(verbNotJunk, threads, 0)
		}
		if unread {
			if kit.IconButton(c, "read", iconMailOpen, locales.MarkRead(), locales.ActionsShortcut(locales.MarkRead(), "Shift+I")).Clicked() {
				a.act(verbRead, threads, 0)
			}
		} else if kit.IconButton(c, "read", iconMail, locales.MarkUnread(), locales.ActionsShortcut(locales.MarkUnread(), "Shift+U")).Clicked() {
			a.act(verbUnread, threads, 0)
		}
		if starred {
			if kit.IconButton(c, "star", iconStarred, locales.Unstar(), locales.ActionsShortcut(locales.Unstar(), "S")).Clicked() {
				a.act(verbStar, threads, 0)
			}
		} else if kit.IconButton(c, "star", iconStar, locales.Star(), locales.ActionsShortcut(locales.Star(), "S")).Clicked() {
			a.act(verbStar, threads, 0)
		}
		if can(verbMove) && kit.IconButton(c, "move", iconFolderInput, locales.MoveTo(), locales.ActionsShortcut(locales.MoveTo(), "V")).Clicked() {
			a.openPalette(true)
		}
		if can(verbSnooze) {
			kit.IconButton(c, "snooze", iconClock, locales.Snooze(), locales.Snooze()).Menu(func(m *ui.Menu) { a.snoozeMenu(m, threads, nil) })
		}
	})
}

// rowMenu is the context menu of a row of the list, which acts on
// threads.
func (a *App) rowMenu(m *ui.Menu, threads []int64, run *func()) {
	groups := a.groups(threads)
	can := func(v verb) bool { return a.canAll(v, groups) }
	do := func(v verb) func() { return func() { a.act(v, threads, 0) } }
	if len(threads) == 1 {
		id := threads[0]
		for _, r := range []struct {
			label string
			mods  ui.Modifiers
			key   ui.Key
			kind  replyKind
		}{{locales.Reply(), 0, ui.KeyR, replyOne}, {locales.ReplyAll(), 0, ui.KeyA, replyAll}, {locales.Forward(), 0, ui.KeyF, forward}} {
			if m.Item(r.label).Shortcut(r.mods, r.key).Chosen() {
				kind := r.kind
				*run = func() { a.replyTo(id, kind) }
			}
		}
		if row := a.list.rows[id]; row.From != "" {
			if m.Item(locales.ActionsFindFrom(row.FromName)).Chosen() {
				from := row.From
				*run = func() { a.search("from:" + from) }
			}
		}
		m.Separator()
	}
	if m.Item(locales.Archive()).Shortcut(0, ui.KeyE).Disabled(!can(verbArchive)).Chosen() {
		*run = do(verbArchive)
	}
	if m.Item(locales.Delete()).Shortcut(0, ui.KeyDelete).Disabled(!can(verbDelete)).Chosen() {
		*run = do(verbDelete)
	}
	if can(verbNotJunk) {
		if m.Item(locales.NotSpam()).Shortcut(ui.Shift, ui.Key1).Chosen() {
			*run = do(verbNotJunk)
		}
	} else if m.Item(locales.ReportSpam()).Shortcut(ui.Shift, ui.Key1).Disabled(!can(verbJunk)).Chosen() {
		*run = do(verbJunk)
	}
	m.Separator()
	unread, starred := a.marks(threads)
	if unread {
		if m.Item(locales.MarkRead()).Shortcut(ui.Shift, ui.KeyI).Chosen() {
			*run = do(verbRead)
		}
	} else if m.Item(locales.MarkUnread()).Shortcut(ui.Shift, ui.KeyU).Chosen() {
		*run = do(verbUnread)
	}
	star := locales.Star()
	if starred {
		star = locales.Unstar()
	}
	if m.Item(star).Shortcut(0, ui.KeyS).Chosen() {
		*run = do(verbStar)
	}
	account, mailbox, one := "", int64(0), len(groups) == 1
	if one {
		account, mailbox = groups[0].account, groups[0].mailbox
	}
	m.Submenu(locales.MoveTo(), func(m *ui.Menu) {
		if !one {
			return
		}
		for _, b := range sorted(a.boxes[account]) {
			if b.NoSelect || b.ID == mailbox {
				continue
			}
			if m.Item(boxPath(b)).Chosen() {
				dest := b.ID
				*run = func() { a.act(verbMove, threads, dest) }
			}
		}
	})
	m.Submenu(locales.Snooze(), func(m *ui.Menu) {
		if can(verbSnooze) {
			a.snoozeMenu(m, threads, run)
		}
	})
	a.categoryMenu(m, threads, run)
}
