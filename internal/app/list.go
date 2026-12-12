package app

import (
	"errors"
	"log"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

// listSource is what a list shows: the threads of a mailbox, of the
// mailboxes of a role of every account, or of a search of either.
type listSource struct {
	account string
	mailbox int64
	query   string
	inbox   bool // a mailbox or mailboxes shown a tab at a time
	unified bool // every account's
	// role is that of the mailboxes of every account a unified list shows:
	// roleSnoozed for their Snoozed, and store.RoleFlagged for their starred
	// mail wherever it is.
	role   string
	tab    store.Category // the tab shown
	server bool           // a search that asked the servers too
	filter store.ListFilter
}

// owner is the account of a thread of a list of every account's, and the
// inbox the list shows it from, 0 for the results of a search.
type owner struct {
	account string
	mailbox int64
}

// listed is what a list's source holds.
type listed struct {
	threads []int64
	from    map[int64]string    // the latest sender of each thread of an inbox
	owners  map[int64]owner     // the owner of each thread of a unified list
	unread  [4]int              // the unread threads of each tab of an inbox
	until   map[int64]time.Time // when each thread of Snoozed comes back
}

// load reads the threads of the source; categories are the tabs the user
// chose for senders, scope the mailboxes of every account a unified list
// shows.
// also are the messages the servers found for a search; one shows an
// inbox's threads in one list, whatever their tabs. open is the thread
// the reader shows, which stays in the tab it was opened from while it
// shows, as a reply would move it to Important.
func (s listSource) load(st *store.Store, categories map[string]store.Category, scope []store.Mailbox, also []int64, one bool, open int64) (listed, error) {
	out := listed{owners: map[int64]owner{}}
	switch {
	case s.query != "":
		account := s.account
		if s.unified {
			account = ""
		}
		q := store.ParseQuery(s.query)
		q.Also = also
		hits, err := st.Search(account, q, 1000)
		for _, h := range hits {
			out.threads = append(out.threads, h.Thread)
			if s.unified {
				out.owners[h.Thread] = owner{h.Account, 0}
			}
		}
		if err == nil {
			out.threads, err = s.narrow(st, account, nil, out.threads, open)
		}
		return out, err
	case s.inbox:
		boxes := []store.Mailbox{{ID: s.mailbox, Account: s.account}}
		if s.unified {
			boxes = scope
		}
		var all []store.InboxThread
		var errs []error
		for _, b := range boxes {
			got, err := st.InboxThreads(b.Account, b.ID, false)
			errs = append(errs, err)
			all = append(all, got...)
			if s.unified {
				for _, t := range got {
					out.owners[t.Thread] = owner{b.Account, b.ID}
				}
			}
		}
		if len(boxes) > 1 {
			slices.SortStableFunc(all, func(x, y store.InboxThread) int { return y.Date.Compare(x.Date) })
		}
		out.from = map[int64]string{}
		for _, t := range all {
			cat, ok := categories[t.From]
			if !ok {
				cat = t.Category()
			}
			if t.Unread {
				out.unread[cat]++
			}
			if one || cat == s.tab || t.Thread == open {
				out.threads = append(out.threads, t.Thread)
				out.from[t.Thread] = t.From
			}
		}
		ids := make([]int64, len(boxes))
		for i, b := range boxes {
			ids[i] = b.ID
		}
		var err error
		out.threads, err = s.narrow(st, "", ids, out.threads, open)
		return out, errors.Join(append(errs, err)...)
	case s.unified && s.role == store.RoleFlagged:
		// As Gmail's Starred, wherever the mail is but the trash and the
		// junk: most accounts have no mailbox of it.
		hits, err := st.Search("", store.ParseQuery("is:starred"), 5000)
		for _, h := range hits {
			out.threads = append(out.threads, h.Thread)
			out.owners[h.Thread] = owner{h.Account, 0}
		}
		if err == nil {
			out.threads, err = s.narrow(st, "", nil, out.threads, open)
		}
		return out, err
	case s.unified:
		ids := make([]int64, len(scope))
		accounts := map[int64]string{}
		for i, b := range scope {
			ids[i] = b.ID
			accounts[b.ID] = b.Account
		}
		placed, err := st.ThreadsOf(ids)
		for _, p := range placed {
			out.threads = append(out.threads, p.Thread)
			out.owners[p.Thread] = owner{accounts[p.Mailbox], p.Mailbox}
		}
		if err == nil {
			out.threads, err = s.narrow(st, "", ids, out.threads, open)
		}
		return out, err
	case s.mailbox != 0:
		threads, err := st.Threads(s.mailbox)
		if err == nil {
			threads, err = s.narrow(st, "", []int64{s.mailbox}, threads, open)
		}
		out.threads = threads
		return out, err
	}
	return out, nil
}

// narrow keeps the threads the source's filter asks for, and the one
// open, which stays while it shows as it would leave an unread list
// once read.
func (s listSource) narrow(st *store.Store, account string, mailboxes, threads []int64, open int64) ([]int64, error) {
	got, err := st.Filtered(account, mailboxes, threads, s.filter)
	if err != nil || s.filter == store.FilterNone || open == 0 || slices.Contains(got, open) || !slices.Contains(threads, open) {
		return got, err
	}
	keep := map[int64]bool{open: true}
	for _, t := range got {
		keep[t] = true
	}
	return slices.DeleteFunc(slices.Clone(threads), func(t int64) bool { return !keep[t] }), nil
}

// threadList is the list of threads beside the reader.
type threadList struct {
	src    *ui.Signal[listSource]
	from   map[int64]string // see listed
	owners map[int64]owner
	unread *ui.Signal[[4]int]
	until  *ui.Signal[map[int64]time.Time] // see listed

	threads *ui.Signal[[]int64]
	loaded  *ui.Signal[bool]                      // threads came for this source
	rows    map[int64]*ui.Signal[store.ThreadRow] // what the rows show, kept while they reload
	fresh   map[int64]bool                        // the rows read since the threads last came
	loading bool                                  // rows are being read
	need    []int64                               // rows shown without a fresh row
	chosen  *ui.Signal[int64]                     // the thread the list's choice is on
	picks   *ui.Set[int64]                        // the threads chosen, when several are
	// checking is set while the threads in picks were checked with the
	// boxes, which choose even one without opening it; seen is what the
	// list held then, which a click on a row changes.
	checking *ui.Signal[bool]
	seen     choice
	opened   *ui.Signal[int64] // the thread the reader shows
	want     int64             // a thread to choose when the threads come
	// keep is the thread the reader showed as the list changed: chosen
	// when the threads come if they hold it, else the reader closes.
	keep int64
	// anchor is the thread whose box was checked last, where a
	// Shift-click on another box checks from.
	anchor int64
	// newer makes the thread a move leaves open the newer one.
	newer bool
	// refined are the threads chosen before a search or a filter changed
	// the source, chosen again as its threads come if it shows them, and
	// refinedChecking the checking then (refine).
	refined         []int64
	refinedChecking bool
	view            *ui.ListElement[int64, int64]
}

func (l *threadList) init() {
	l.src = ui.NewSignal(listSource{})
	l.unread = ui.NewSignal([4]int{})
	l.until = ui.NewSignalFunc(map[int64]time.Time(nil), maps.Equal)
	l.threads = ui.NewSignalFunc([]int64(nil), slices.Equal)
	l.loaded = ui.NewSignal(false)
	l.rows, l.fresh = map[int64]*ui.Signal[store.ThreadRow]{}, map[int64]bool{}
	l.chosen, l.opened = ui.NewSignal[int64](0), ui.NewSignal[int64](0)
	l.picks = ui.NewSet[int64]()
	l.checking = ui.NewSignal(false)
}

type choice struct {
	chosen int64
	picks  []int64
}

func (l *threadList) choice() choice {
	return choice{chosen: l.chosen.Get(), picks: slices.Sorted(slices.Values(l.picks.Keys()))}
}

func sameChoice(x, y choice) bool { return x.chosen == y.chosen && slices.Equal(x.picks, y.picks) }

// checked tells whether the threads in picks are a choice of several to
// act on, rather than the one open.
func (l *threadList) checked() bool {
	return l.picks.Len() > 1 || l.checking.Get() && l.picks.Len() > 0
}

// check checks or unchecks a thread's box, and with shift the boxes
// from the one checked last to it. The first box checked leaves the thread
// open out.
func (l *threadList) check(id int64, on, shift bool) {
	if !l.checked() {
		l.picks.Clear()
	}
	threads := l.threads.Peek()
	from, to := slices.Index(threads, l.anchor), slices.Index(threads, id)
	if !shift || from < 0 || to < 0 {
		from = to
	}
	for i := min(from, to); i <= max(from, to); i++ {
		if i >= 0 {
			l.picks.Set(threads[i], on)
		}
	}
	l.anchor = id
	l.checking.Set(l.picks.PeekLen() > 0)
	l.seen = ui.Untrack(l.choice)
}

// checkAll checks every thread listed, or none.
func (l *threadList) checkAll(on bool) {
	threads := l.threads.Peek()
	if on {
		l.picks.Replace(threads...)
	} else {
		l.picks.Clear()
	}
	l.checking.Set(on && len(threads) > 0)
	l.seen = ui.Untrack(l.choice)
}

// clicked ends the checking once the list's choice changed by a click or
// a key, unless that left several threads chosen.
func (l *threadList) clicked(now choice) {
	if !l.checking.Peek() || sameChoice(now, l.seen) {
		return
	}
	l.checking.Set(l.picks.PeekLen() > 1)
	l.seen = now
}

func (l *threadList) source() listSource { return l.src.Get() }

// show shows a source afresh.
func (l *threadList) show(s listSource) {
	l.src.Set(s)
	l.from, l.owners = nil, nil
	l.unread.Set([4]int{})
	l.threads.Set(nil)
	l.loaded.Set(false)
	clear(l.fresh)
	l.need = nil
	l.chosen.Set(0)
	l.picks.Clear()
	l.checking.Set(false)
	l.seen = choice{}
	l.opened.Set(0)
	l.want, l.keep, l.anchor, l.newer = 0, 0, 0, false
	l.refined = nil
}

// refine shows the source a search or a filter narrowed or widened,
// keeping chosen the threads it still shows (setThreads).
func (l *threadList) refine(s listSource) {
	picks, checking, anchor := l.picks.PeekKeys(), l.checking.Peek(), l.anchor
	if l.refined != nil {
		// Refined again before the threads came: those chosen are still
		// the ones from before.
		picks, checking = l.refined, l.refinedChecking
	}
	l.show(s)
	l.refined, l.refinedChecking, l.anchor = picks, checking, anchor
}

// choose chooses a thread's row alone, as a click on it does, or none.
func (l *threadList) choose(id int64) {
	l.picks.Clear()
	l.checking.Set(false)
	if id != 0 && slices.Contains(l.threads.Peek(), id) {
		l.picks.Add(id)
	} else {
		id = 0
	}
	l.chosen.Set(id)
}

// row is what the row of a thread shows.
func (l *threadList) row(id int64) *ui.Signal[store.ThreadRow] {
	r, ok := l.rows[id]
	if !ok {
		r = ui.NewSignalFunc(store.ThreadRow{}, func(x, y store.ThreadRow) bool { return reflect.DeepEqual(x, y) })
		l.rows[id] = r
	}
	return r
}

// rowOf is what the row of a thread shows now.
func (l *threadList) rowOf(id int64) store.ThreadRow {
	if r, ok := l.rows[id]; ok {
		return r.Peek()
	}
	return store.ThreadRow{}
}

func (a *App) setThreads(got listed) {
	l := &a.list
	l.threads.Set(got.threads)
	l.from, l.owners = got.from, got.owners
	l.unread.Set(got.unread)
	l.until.Set(got.until)
	// Threads the list no longer shows leave the choice, as Explorer's rows
	// a search hides: an action acts on what shows.
	shown := make(map[int64]bool, len(got.threads))
	for _, id := range got.threads {
		shown[id] = true
	}
	if l.refined != nil {
		l.picks.Replace(l.refined...)
		l.checking.Set(l.refinedChecking)
		l.refined = nil
	}
	for _, id := range l.picks.PeekKeys() {
		if !shown[id] {
			l.picks.Delete(id)
		}
	}
	if l.picks.PeekLen() == 0 {
		l.checking.Set(false)
	}
	l.seen = ui.Untrack(l.choice)
	if l.want != 0 && slices.Contains(got.threads, l.want) {
		l.choose(l.want)
		l.want = 0
	}
	l.loaded.Set(true)
	clear(l.fresh)
	for id := range l.rows {
		if !slices.Contains(got.threads, id) {
			delete(l.rows, id)
		}
	}
	// The rows in view stay: they read theirs again.
	if l.view != nil && l.view.Valid() {
		first, last := l.view.Visible()
		for i := max(first, 0); i <= last && i < len(got.threads); i++ {
			l.need = append(l.need, got.threads[i])
		}
	}
	a.readRows()
}

// needRow asks for the row of a thread shown, once the rows in view are
// made.
func (a *App) needRow(id int64) {
	l := &a.list
	l.need = append(l.need, id)
	if len(l.need) == 1 {
		ui.Current().Post(a.readRows)
	}
}

// ownersOf groups threads listed by the account and mailbox whose rows
// show them.
func (l *threadList) ownersOf(ids []int64) map[owner][]int64 {
	src := l.src.Peek()
	owners := map[owner][]int64{}
	for _, id := range ids {
		o, ok := l.owners[id]
		if !ok {
			o = owner{src.account, src.mailbox}
			if src.query != "" {
				o.mailbox = 0
			}
		}
		owners[o] = append(owners[o], id)
	}
	return owners
}

// readThreadRows reads the rows of threads grouped by ownersOf, off the
// main thread.
func (a *App) readThreadRows(owners map[owner][]int64) map[int64]store.ThreadRow {
	rows := map[int64]store.ThreadRow{}
	for o, ids := range owners {
		got, err := a.store.ThreadRows(o.account, o.mailbox, ids)
		if err != nil {
			log.Printf("rows: %v", err)
		}
		maps.Copy(rows, got)
	}
	return rows
}

// readRows reads the rows the list made without a fresh row for, and
// those around them, which scrolling shows next.
func (a *App) readRows() {
	l := &a.list
	if len(l.need) == 0 || l.loading {
		return
	}
	threads := l.threads.Peek()
	lo, hi := len(threads), -1
	for _, id := range l.need {
		if i := slices.Index(threads, id); i >= 0 {
			lo, hi = min(lo, i), max(hi, i)
		}
	}
	l.need = nil
	if hi < 0 {
		return
	}
	lo, hi = max(lo-40, 0), min(hi+40, len(threads)-1)
	var ids []int64
	for _, id := range threads[lo : hi+1] {
		if !l.fresh[id] {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	l.loading = true
	src := l.src.Peek()
	owners := l.ownersOf(ids)
	go func() {
		rows := a.readThreadRows(owners)
		a.post(func() {
			l.loading = false
			if l.src.Peek() == src {
				for _, id := range ids {
					l.fresh[id] = true
					if r, ok := rows[id]; ok {
						l.row(id).Set(r)
					}
				}
			}
			a.readRows()
		})
	}()
}
