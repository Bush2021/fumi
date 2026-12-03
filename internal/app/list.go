package app

import (
	"errors"
	"log"
	"maps"
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

// listSource is what a list shows: the threads of a mailbox, of the
// inboxes of every account, or of a search of either.
type listSource struct {
	account string
	mailbox int64
	query   string
	inbox   bool           // a mailbox or mailboxes shown a tab at a time
	unified bool           // the inboxes of every account
	tab     store.Category // the tab shown
	server  bool           // a search that asked the servers too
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
	from    map[int64]string // the latest sender of each thread of an inbox
	owners  map[int64]owner  // the owner of each thread of a unified list
	unread  [4]int           // the unread threads of each tab of an inbox
}

// load reads the threads of the source; categories are the tabs the user
// chose for senders, inboxes the inboxes of every account.
// also are the messages the servers found for a search; one shows an
// inbox's threads in one list, whatever their tabs. open is the thread
// the reader shows, which stays in the tab it was opened from while it
// shows, as a reply would move it to Important.
func (s listSource) load(st *store.Store, categories map[string]store.Category, inboxes []store.Mailbox, also []int64, one bool, open int64) (listed, error) {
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
		return out, err
	case s.inbox:
		boxes := []store.Mailbox{{ID: s.mailbox, Account: s.account}}
		if s.unified {
			boxes = inboxes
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
		return out, errors.Join(errs...)
	case s.mailbox != 0:
		var err error
		out.threads, err = st.Threads(s.mailbox)
		return out, err
	}
	return out, nil
}

// threadList is the list of threads beside the reader.
type threadList struct {
	account string
	mailbox int64
	query   string // the search typed, which the list shows the results of
	inbox   bool
	unified bool
	tab     store.Category
	server  bool
	from    map[int64]string // see listed
	owners  map[int64]owner
	unread  [4]int

	threads []int64
	loaded  bool                      // threads came for this source
	rows    map[int64]store.ThreadRow // what the rows show, kept while they reload
	fresh   map[int64]bool            // the rows read since the threads last came
	loading bool                      // rows are being read
	state   ui.ListState
	chosen  int
	picks   ui.Selection[int64] // the threads chosen, when several are
	// checking is set while the threads in picks were checked with the
	// boxes, which choose even one without opening it; seen is what the
	// list held then, which a click on a row changes.
	checking bool
	seen     choice
	opened   int64 // the thread the reader shows
	want     int64 // a thread to choose when the threads come
	// keep is the thread the reader showed as the list changed: chosen
	// when the threads come if they hold it, else the reader closes.
	keep int64
	// anchor is the thread whose box was checked last, where a
	// Shift-click on another box checks from.
	anchor int64
	// newer makes the thread a move leaves open the newer one.
	newer bool
}

type choice struct {
	chosen int64
	picks  []int64
}

func (l *threadList) choice() choice {
	ch := choice{picks: slices.Sorted(l.picks.All())}
	if l.chosen >= 0 && l.chosen < len(l.threads) {
		ch.chosen = l.threads[l.chosen]
	}
	return ch
}

// checked tells whether the threads in picks are a choice of several to
// act on, rather than the one open.
func (l *threadList) checked() bool {
	return l.picks.Len() > 1 || l.checking && l.picks.Len() > 0
}

// check checks or unchecks a thread's box, and with shift the boxes
// from the one checked last to it. The first box checked leaves the thread
// open out.
func (l *threadList) check(id int64, on, shift bool) {
	if !l.checked() {
		l.picks.Clear()
	}
	from, to := slices.Index(l.threads, l.anchor), slices.Index(l.threads, id)
	if !shift || from < 0 || to < 0 {
		from = to
	}
	for i := min(from, to); i <= max(from, to); i++ {
		if i < 0 {
			continue
		}
		if on {
			l.picks.Add(l.threads[i])
		} else {
			l.picks.Remove(l.threads[i])
		}
	}
	l.anchor = id
	l.checking = l.picks.Len() > 0
	l.seen = l.choice()
}

// checkAll checks every thread listed, or none.
func (l *threadList) checkAll(on bool) {
	l.picks.Clear()
	if on {
		for _, id := range l.threads {
			l.picks.Add(id)
		}
	}
	l.checking = on && len(l.threads) > 0
	l.seen = l.choice()
}

// clicked ends the checking once the list's choice changed by a click or
// a key, unless that left several threads chosen.
func (l *threadList) clicked() {
	if !l.checking {
		return
	}
	now := l.choice()
	if now.chosen == l.seen.chosen && slices.Equal(now.picks, l.seen.picks) {
		return
	}
	l.checking = l.picks.Len() > 1
	l.seen = now
}

func (l *threadList) source() listSource {
	return listSource{l.account, l.mailbox, l.query, l.inbox, l.unified, l.tab, l.server}
}

// show shows a source afresh.
func (l *threadList) show(s listSource) {
	*l = threadList{account: s.account, mailbox: s.mailbox, query: s.query, inbox: s.inbox, unified: s.unified, tab: s.tab, server: s.server,
		rows: map[int64]store.ThreadRow{}, fresh: map[int64]bool{}, chosen: -1}
}

// choose chooses row i alone, as a click on it does: the list's choice
// follows its thread as rows come and go only while the selection holds it.
func (l *threadList) choose(i int) {
	l.picks.Clear()
	l.checking = false
	if i >= 0 && i < len(l.threads) {
		l.picks.Add(l.threads[i])
	}
	// The view sets it too, but a list reset has not been built yet.
	l.state.Selected = &l.chosen
	l.state.Choose(i)
}

func (l *threadList) setThreads(got listed) {
	l.threads, l.from, l.owners, l.unread = got.threads, got.from, got.owners, got.unread
	if l.want != 0 {
		if i := slices.Index(l.threads, l.want); i >= 0 {
			l.choose(i)
			l.want = 0
		}
	}
	l.loaded = true
	clear(l.fresh)
}

// rowsNeeded reads the rows the list built without a fresh row for, and
// those around them, which scrolling shows next.
func (a *App) rowsNeeded(need []int) {
	l := &a.list
	if len(need) == 0 || l.loading {
		return
	}
	lo, hi := slices.Min(need)-40, slices.Max(need)+40
	lo, hi = max(lo, 0), min(hi, len(l.threads)-1)
	var ids []int64
	for i := lo; i <= hi; i++ {
		if !l.fresh[l.threads[i]] {
			ids = append(ids, l.threads[i])
		}
	}
	if len(ids) == 0 {
		return
	}
	l.loading = true
	src := l.source()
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
	go func() {
		rows := map[int64]store.ThreadRow{}
		for o, ids := range owners {
			got, err := a.store.ThreadRows(o.account, o.mailbox, ids)
			if err != nil {
				log.Printf("rows: %v", err)
			}
			maps.Copy(rows, got)
		}
		a.update(func() {
			l.loading = false
			if l.source() != src {
				return
			}
			for _, id := range ids {
				l.fresh[id] = true
				if r, ok := rows[id]; ok {
					l.rows[id] = r
				}
			}
		})
	}()
}
