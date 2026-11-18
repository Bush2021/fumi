package app

import (
	"log"
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

// listSource is what a list shows: the threads of a mailbox, or of a
// search of an account.
type listSource struct {
	account string
	mailbox int64
	query   string
	inbox   bool           // the mailbox is an inbox, shown a tab at a time
	tab     store.Category // the tab shown
}

// listed is what a list's source holds.
type listed struct {
	threads []int64
	from    map[int64]string // the latest sender of each thread of an inbox
	unread  [4]int           // the unread threads of each tab of an inbox
}

// load reads the threads of the source; categories are the tabs the user
// chose for senders.
func (s listSource) load(st *store.Store, categories map[string]store.Category) (listed, error) {
	var out listed
	var err error
	switch {
	case s.query != "":
		out.threads, err = st.Search(s.account, store.ParseQuery(s.query), 1000)
	case s.mailbox == 0:
	case s.inbox:
		var all []store.InboxThread
		all, err = st.InboxThreads(s.account, s.mailbox, false)
		out.from = map[int64]string{}
		for _, t := range all {
			cat, ok := categories[t.From]
			if !ok {
				cat = t.Category()
			}
			if t.Unread {
				out.unread[cat]++
			}
			if cat == s.tab {
				out.threads = append(out.threads, t.Thread)
				out.from[t.Thread] = t.From
			}
		}
	default:
		out.threads, err = st.Threads(s.mailbox)
	}
	return out, err
}

// threadList is the list of threads beside the reader.
type threadList struct {
	account string
	mailbox int64
	query   string // the search typed, which the list shows the results of
	inbox   bool
	tab     store.Category
	from    map[int64]string // see listed
	unread  [4]int

	threads []int64
	loaded  bool                      // threads came for this source
	rows    map[int64]store.ThreadRow // what the rows show, kept while they reload
	fresh   map[int64]bool            // the rows read since the threads last came
	loading bool                      // rows are being read
	state   ui.ListState
	chosen  int
	picks   ui.Selection[int64] // the threads chosen, when several are
	opened  int64               // the thread the reader shows
}

func (l *threadList) source() listSource {
	return listSource{l.account, l.mailbox, l.query, l.inbox, l.tab}
}

// reset shows a mailbox afresh.
func (l *threadList) reset(account string, mailbox int64) {
	*l = threadList{account: account, mailbox: mailbox, rows: map[int64]store.ThreadRow{}, fresh: map[int64]bool{}, chosen: -1}
}

// choose chooses row i alone, as a click on it does: the list's choice
// follows its thread as rows come and go only while the selection holds it.
func (l *threadList) choose(i int) {
	l.picks.Clear()
	if i >= 0 && i < len(l.threads) {
		l.picks.Add(l.threads[i])
	}
	l.state.Choose(i)
}

func (l *threadList) setThreads(got listed) {
	l.threads, l.from, l.unread = got.threads, got.from, got.unread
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
	go func() {
		mailbox := src.mailbox
		if src.query != "" {
			mailbox = 0
		}
		rows, err := a.store.ThreadRows(src.account, mailbox, ids)
		if err != nil {
			log.Printf("rows: %v", err)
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
