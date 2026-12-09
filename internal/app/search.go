package app

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/locales"
)

// serverSearch is what the servers found for the search the list shows:
// the local search knows the words of the bodies fetched alone.
type serverSearch struct {
	source listSource
	ids    []int64
	busy   bool
	err    string
}

// search shows what a query finds, as typed in the search field.
func (a *App) search(q string) {
	a.typed.Set(q)
	a.applySearch()
}

// endSearch leaves the search for the mailbox it was typed in.
func (a *App) endSearch() {
	a.typed.Set("")
	src := a.list.src.Peek()
	src.query, src.server = "", false
	a.list.show(src)
	a.reader.close()
	a.reload()
}

// searchServers asks the servers of the accounts the list searches for
// what they find, and shows it with what the cache found.
func (a *App) searchServers() {
	l := &a.list
	src := l.src.Peek()
	if src.query == "" || src.server {
		return
	}
	src.server = true
	l.src.Set(src)
	a.found.Set(serverSearch{source: src, busy: true})
	engines := map[string]backend.Engine{}
	for _, acc := range a.accounts.List {
		if (src.unified || acc.ID == src.account) && a.engine(acc.ID) != nil {
			engines[acc.ID] = a.engine(acc.ID)
		}
	}
	query := src.query
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var mu sync.Mutex
		var ids []int64
		var errs []error
		var wg sync.WaitGroup
		for _, e := range engines {
			wg.Go(func() {
				got, err := e.Search(ctx, query)
				mu.Lock()
				ids = append(ids, got...)
				errs = append(errs, err)
				mu.Unlock()
			})
		}
		wg.Wait()
		err := errors.Join(errs...)
		a.post(func() {
			found := a.found.Peek()
			if found.source != src {
				return
			}
			found.ids, found.busy = ids, false
			if err != nil {
				log.Printf("search: %v", err)
				found.err = errorText(err)
			}
			a.found.Set(found)
			a.reload()
		})
	}()
}

// searchTerms are the terms the chips below the search field add, as
// Gmail's.
var searchTerms = []struct {
	label func() string
	term  string
}{{locales.SearchUnread, "is:unread"}, {locales.SearchStarred, "is:starred"}, {locales.SearchHasAttachment, "has:attachment"}}

// searchChips narrow the search typed, and ask the servers.
func (a *App) searchChips() {
	ui.Row().Key("chips").Style(s.Padding(0, 16, 8, kit.PageSide), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
		for _, t := range searchTerms {
			has := func(f string) bool { return strings.EqualFold(f, t.term) }
			on := ui.NewSignal(false)
			ui.Watch(func() bool { return slices.ContainsFunc(strings.Fields(a.typed.Get()), has) }, func(v, _ bool) { on.Set(v) })
			ui.Toggle(on, t.label()).Key(t.term).OnChange(func() {
				words := slices.DeleteFunc(strings.Fields(a.typed.Peek()), has)
				if on.Peek() {
					words = append(words, t.term)
				}
				a.search(strings.Join(words, " "))
			})
		}
		ui.Show(func() bool {
			q := strings.TrimSpace(a.list.source().query)
			return q != "" && !slices.ContainsFunc(a.shownSettings.Get().Searches, func(sv config.SavedSearch) bool { return sv.Query == q })
		}, func() {
			textButton("save-search", locales.SearchSave()).OnClick(a.saveSearch)
			textButton("rule-from-search", locales.RulesFromSearch()).OnClick(func() { a.newRule(a.list.src.Peek().query) })
		})
		ui.Show(func() bool { return a.list.source().query != "" && len(a.list.threads.Get()) > 0 }, func() {
			ui.Spacer()
			a.serverSearchRow()
		})
	})
}

// serverShows is what the row of the servers' search shows.
type serverShows struct {
	asked, busy bool
	err         string
}

// serverSearchRow offers to ask the servers what the search finds, and
// tells how that goes.
func (a *App) serverSearchRow() {
	l := &a.list
	ui.Row().Key("server-search").Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.DynamicOn(func() serverShows {
			if !l.source().server {
				return serverShows{}
			}
			found := a.found.Get()
			return serverShows{asked: true, busy: found.busy, err: found.err}
		}, func(st serverShows) {
			switch {
			case !st.asked:
				textButton("ask", locales.SearchOnServer()).Tooltip(locales.SearchOnServerTip()).OnClick(a.searchServers)
			case st.busy:
				ui.Spinner()
				kit.Muted(locales.SearchSearching())
			case st.err != "":
				ui.Text(locales.SearchFailed(st.err)).Style(s.TextColor(s.Palette.Danger)).Selectable()
			default:
				kit.Muted(locales.SearchIncludesServer())
			}
		})
	})
}
