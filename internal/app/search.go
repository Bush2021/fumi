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
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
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
	a.typed, a.typedAt = q, time.Time{}
}

// endSearch leaves the search for the mailbox it was typed in.
func (a *App) endSearch() {
	a.typed = ""
	src := a.list.source()
	src.query, src.server = "", false
	a.list.show(src)
	a.reader.close()
	a.reload()
}

// searchServers asks the servers of the accounts the list searches for
// what they find, and shows it with what the cache found.
func (a *App) searchServers() {
	l := &a.list
	if l.query == "" || l.server {
		return
	}
	src := l.source()
	src.server = true
	l.server = true
	a.found = serverSearch{source: src, busy: true}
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
		a.update(func() {
			if a.found.source != src {
				return
			}
			a.found.ids, a.found.busy = ids, false
			if err != nil {
				log.Printf("search: %v", err)
				a.found.err = errorText(err)
			}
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
func (a *App) searchChips(c *ui.Context) {
	ui.Row(c.Key("chips")).Padding(0, 16, 8, kit.PageSide).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
		for _, s := range searchTerms {
			on := slices.ContainsFunc(strings.Fields(a.typed), func(f string) bool { return strings.EqualFold(f, s.term) })
			ui.Toggle(c.Key(s.term), &on, s.label()).OnClick(func() {
				words := slices.DeleteFunc(strings.Fields(a.typed), func(f string) bool { return strings.EqualFold(f, s.term) })
				if on {
					words = append(words, s.term)
				}
				a.search(strings.Join(words, " "))
			})
		}
		if a.list.query != "" && len(a.list.threads) > 0 {
			ui.Spacer(c)
			a.serverSearchRow(c)
		}
	})
}

// serverSearchRow offers to ask the servers what the search finds, and
// tells how that goes.
func (a *App) serverSearchRow(c *ui.Context) {
	l := &a.list
	t := c.Theme()
	ui.Row(c.Key("server-search")).Gap(8).AlignItems(ui.Center).Children(func() {
		switch {
		case !l.server:
			if textButton(c, "ask", locales.SearchOnServer()).Tooltip(locales.SearchOnServerTip()).Clicked() {
				a.searchServers()
			}
		case a.found.busy:
			ui.Spinner(c)
			kit.Muted(c, locales.SearchSearching())
		case a.found.err != "":
			ui.Text(c, locales.SearchFailed(a.found.err)).TextColor(t.Danger).Selectable()
		default:
			kit.Muted(c, locales.SearchIncludesServer())
		}
	})
}
