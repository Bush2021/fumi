package app

import (
	"log"
	"slices"
	"strconv"

	kit "github.com/Bush2021/mygo-kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// tabs are the inbox's, in the order shown.
var tabs = []struct {
	cat   store.Category
	key   string
	label func() string
	words string
}{
	{store.Important, "important", locales.CategoriesImportant, "primary important zhongyao"},
	{store.Notifications, "notifications", locales.CategoriesNotifications, "notifications updates tongzhi"},
	{store.Newsletters, "newsletters", locales.CategoriesNewsletters, "newsletters lists dingyue"},
	{store.Other, "other", locales.CategoriesOther, "other qita"},
}

// categories are the tabs the user chose for senders.
func (a *App) categories() map[string]store.Category {
	out := make(map[string]store.Category, len(a.settings.Categories))
	for addr, key := range a.settings.Categories {
		for _, t := range tabs {
			if t.key == key {
				out[addr] = t.cat
			}
		}
	}
	return out
}

// inboxUnread counts the unread threads an inbox's badge shows: those of
// its Important tab, or every one when one is set and it has no tabs.
func inboxUnread(st *store.Store, account string, inbox int64, categories map[string]store.Category, one bool) int {
	threads, err := st.InboxThreads(account, inbox, true)
	if err != nil {
		log.Printf("unread: %v", err)
	}
	n := 0
	for _, t := range threads {
		cat, ok := categories[t.From]
		if !ok {
			cat = t.Category()
		}
		if one || cat == store.Important {
			n++
		}
	}
	return n
}

// tabBar shows the inbox's tabs above its threads.
func (a *App) tabBar() {
	l := &a.list
	index := func() int {
		cur := l.source().tab
		for i, t := range tabs {
			if t.cat == cur {
				return i
			}
		}
		return 0
	}
	chosen := ui.NewSignal(ui.Untrack(index))
	ui.Watch(index, func(i, _ int) { chosen.Set(i) })
	ui.Row().Style(s.Padding(0, 16, 8, kit.PageSide)).Children(func() {
		// The labels count the unread threads of each tab.
		ui.DynamicOn(l.unread.Get, func(unread [4]int) {
			labels := make([]string, len(tabs))
			for i, t := range tabs {
				labels[i] = t.label()
				if n := unread[t.cat]; n > 0 {
					labels[i] += " " + strconv.Itoa(n)
				}
			}
			kit.Segmented("tabs", chosen, labels...).OnChange(func() { a.showTab(tabs[chosen.Peek()].cat) })
		})
	})
}

func (a *App) showTab(cat store.Category) {
	l := &a.list
	src, unread := l.src.Peek(), l.unread.Peek()
	if cat == src.tab {
		return
	}
	src.tab = cat
	l.show(src)
	l.unread.Set(unread)
	a.reader.close()
	a.reload()
}

// senders are the latest senders of threads of the inbox shown.
func (a *App) senders(threads []int64) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range threads {
		if f := a.list.from[t]; f != "" && !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// recategorize puts the senders of threads, and their mail to come, in a
// tab.
func (a *App) recategorize(threads []int64, cat store.Category) {
	from := a.senders(threads)
	if len(from) == 0 {
		return
	}
	if a.settings.Categories == nil {
		a.settings.Categories = map[string]string{}
	}
	label := func() string { return "" }
	for _, t := range tabs {
		if t.cat == cat {
			for _, f := range from {
				a.settings.Categories[f] = t.key
			}
			label = t.label
		}
	}
	a.saveSettings()
	var leaving []int64
	shown := a.list.src.Peek().tab
	for _, t := range a.list.threads.Peek() {
		if slices.Contains(from, a.list.from[t]) && cat != shown {
			leaving = append(leaving, t)
		}
	}
	a.advance(leaving)
	a.toast(func() ui.Toast {
		return ui.Toast{ID: "category", Title: locales.CategoriesMoved(len(from), from[0], label())}
	})
	a.reload()
}

// categoryMenu offers the tabs to move the senders of threads to.
func (a *App) categoryMenu(m *ui.Menu, threads []int64) {
	src := a.list.src.Peek()
	if a.settings.OneInbox || !src.inbox || src.query != "" || len(a.senders(threads)) == 0 {
		return
	}
	m.Submenu(locales.CategoriesMoveTo(), func(m *ui.Menu) {
		for _, t := range tabs {
			m.Item(t.label()).Disabled(t.cat == src.tab).OnClick(func() { a.recategorize(threads, t.cat) })
		}
	})
}
