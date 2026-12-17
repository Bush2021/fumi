package app

import (
	"slices"
	"strconv"
	"strings"

	kit "github.com/Bush2021/mygo-kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// navSaved starts the sidebar's ID of a saved search, its query after.
const navSaved = "q:"

// savedSearch is the search saved of a sidebar's ID.
func (a *App) savedSearch(nav string) (config.SavedSearch, bool) {
	q, ok := strings.CutPrefix(nav, navSaved)
	if !ok {
		return config.SavedSearch{}, false
	}
	i := slices.IndexFunc(a.settings.Searches, func(s config.SavedSearch) bool { return s.Query == q })
	if i < 0 {
		return config.SavedSearch{}, false
	}
	return a.settings.Searches[i], true
}

// saveSearch keeps the search the list shows in the sidebar, named as
// typed.
func (a *App) saveSearch() {
	q := strings.TrimSpace(a.list.src.Peek().query)
	if q == "" || slices.ContainsFunc(a.settings.Searches, func(s config.SavedSearch) bool { return s.Query == q }) {
		return
	}
	a.settings.Searches = append(slices.Clone(a.settings.Searches), config.SavedSearch{Name: q, Query: q})
	a.settings.Last = navSaved + q
	a.saveSettings()
	a.nav.Set(navSaved + q)
	a.reload()
}

// savedNav lists the searches saved, with how many threads of each are
// unread.
func (a *App) savedNav(shown *ui.Signal[string]) {
	searches := func() []config.SavedSearch { return a.shownSettings.Get().Searches }
	ui.Show(func() bool { return len(searches()) > 0 }, func() {
		ui.SidebarSection(locales.SearchSavedTitle(), a.savedOpen, func() {
			ui.For(searches, func(sv config.SavedSearch) string { return sv.Query }, func(sv config.SavedSearch) {
				id := navSaved + sv.Query
				item := kit.NavItem(shown, id, iconSearch, sv.Name, func() {
					badge(func() int { return a.savedUnread.Get()[sv.Query] })
				})
				item.Tooltip(sv.Query)
				item.ContextMenu(func(m *ui.Menu) {
					m.Item(locales.SearchRename()).OnClick(func() {
						a.renaming.name.Set(sv.Name)
						a.renaming.query.Set(sv.Query)
					})
					m.Item(locales.Delete()).Danger().OnClick(func() { a.dropSearch(sv.Query) })
				})
			})
		}).Key("saved")
	})
}

func (a *App) dropSearch(q string) {
	a.settings.Searches = slices.DeleteFunc(slices.Clone(a.settings.Searches), func(s config.SavedSearch) bool { return s.Query == q })
	a.saveSettings()
	if a.nav.Peek() == navSaved+q {
		a.endSearch()
		a.choose(a.homeNav())
	}
}

// searchRenaming is the dialog that names a saved search again.
type searchRenaming struct {
	query *ui.Signal[string] // the search's, "" while closed
	name  *ui.Signal[string]
}

func (a *App) renameSearchDialog() {
	r := &a.renaming
	ui.DialogFor(r.query, func(q string, _ ui.Element) {
		done := func() {
			name := strings.TrimSpace(r.name.Peek())
			if name == "" {
				return
			}
			searches := slices.Clone(a.settings.Searches)
			if i := slices.IndexFunc(searches, func(s config.SavedSearch) bool { return s.Query == q }); i >= 0 {
				searches[i].Name = name
				a.settings.Searches = searches
				a.saveSettings()
			}
			r.query.Set("")
		}
		ui.Column().Style(s.Width(400), s.Gap(16)).Children(func() {
			ui.Text(locales.SearchRenameTitle()).Style(dialogTitle)
			ui.TextInput(r.name).OnSubmit(done).Key("search-name").AutoFocus().Label(locales.SearchName())
			kit.Muted(q)
			ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
				kit.Button(locales.Cancel()).OnClick(func() { r.query.Set("") })
				ui.PrimaryButton(locales.Save()).Disabled(func() bool { return strings.TrimSpace(r.name.Get()) == "" }).OnClick(done)
			})
		})
	})
}

// savedUnreadOf counts the unread threads of each search saved. It runs off
// the main thread.
func (a *App) savedUnreadOf(searches []config.SavedSearch) map[string]int {
	out := map[string]int{}
	unread := store.Parse("is:unread")
	for _, sv := range searches {
		q := store.Query{Expr: store.Expr{Op: store.OpAnd, Kids: []store.Expr{store.Parse(sv.Query), unread}}}
		hits, _ := a.store.Search("", q, 1000)
		out[sv.Query] = len(hits)
	}
	return out
}

// searchSyntax are the terms the search field's help offers, as they are
// typed and what they find.
var searchSyntax = []struct {
	term string
	what func() string
}{
	{"from:", locales.SearchFrom},
	{"to:", locales.SearchTo},
	{"with:", locales.SearchWith},
	{"subject:", locales.SearchSubject},
	{"filename:", locales.SearchFilename},
	{"in:", locales.SearchIn},
	{"is:unread", locales.SearchUnread},
	{"is:starred", locales.SearchStarred},
	{"has:attachment", locales.SearchHasAttachment},
	{"after:" + "2026-01-31", locales.SearchAfter},
	{"newer_than:7d", locales.SearchNewerThan},
	{"larger:5M", locales.SearchLarger},
	{"a OR b", locales.SearchOr},
	{"-word", locales.SearchNot},
	{"\"…\"", locales.SearchPhrase},
}

// syntaxButton lists the terms a search knows; one chosen goes into the
// field.
func (a *App) syntaxButton() {
	kit.IconButton("search-help", iconHelp, locales.SearchSyntax(), "").Menu(func(m *ui.Menu) {
		for _, t := range searchSyntax {
			m.Item(t.what()).Trailing(t.term).OnClick(func() {
				typed := strings.TrimSpace(a.typed.Peek())
				if typed != "" {
					typed += " "
				}
				a.typed.Set(typed + t.term)
				a.searchField.Focus()
			})
		}
	})
}

// homeNav is the sidebar's first inbox: every account's, or the first
// account's.
func (a *App) homeNav() string {
	if len(a.accounts.List) > 1 {
		return navUnified
	}
	for _, acc := range a.accounts.List {
		if b, ok := a.roleBox(acc.ID, store.RoleInbox); ok {
			return "m" + strconv.FormatInt(b.ID, 10)
		}
	}
	return ""
}
