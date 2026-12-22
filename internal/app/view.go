package app

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// searchDelay is how long typing pauses before the list shows what it
// finds.
const searchDelay = 250 * time.Millisecond

func (a *App) view() {
	c := ui.Current()
	a.c = c
	kit.Apply()
	kit.Shell(a.sidebar, a.page)
	if !a.settings.TrayTold && a.setTrayIcon != nil {
		// Once, on the first run: closing the window leaves Fumi running in
		// the tray, to tell of new mail.
		a.settings.TrayTold = true
		// After the view is made: the toast and the settings shown are
		// signals.
		c.Post(func() {
			a.saveSettings()
			c.AddToast(ui.Toast{Title: locales.TrayStays(), Timeout: 10 * time.Second})
		})
	}
	a.accountDialog()
	a.confirmDialog()
	a.serverDialog()
	a.signatureDialog()
	a.identityDialog()
	a.unsubscribeDialog()
	a.blockDialog()
	a.snoozeDialog()
	a.renameSearchDialog()
	a.ruleDialog()
	a.folderDialog()
	a.folderDeletionDialog()
	a.subscriptionDialog()
	a.unsubscribeCalendarDialog()
	a.paletteView()
	a.shortcuts()
	// The toasts asked for while the window was closed.
	if waiting := a.toasts; len(waiting) > 0 {
		a.toasts = nil
		c.Post(func() {
			for _, mk := range waiting {
				a.showToast(mk)
			}
		})
	}
	// The toasts showing say it again in another language.
	ui.Watch(i18n.Locale, func(_, prev string) {
		if prev != "" {
			for _, mk := range a.shown {
				a.showToast(mk)
			}
		}
	})
}

// roleOrder is the order of an account's mailboxes in the sidebar.
var roleOrder = map[string]int{store.RoleInbox: 0, store.RoleFlagged: 1, store.RoleDrafts: 2, store.RoleSent: 3,
	store.RoleArchive: 4, store.RoleAll: 5, store.RoleJunk: 6, store.RoleTrash: 7, "": 8}

var roleIcons = map[string]*ui.SVG{store.RoleInbox: iconInbox, store.RoleFlagged: iconStar, store.RoleDrafts: iconDraft,
	store.RoleSent: iconSend, store.RoleArchive: iconArchive, store.RoleAll: iconMail, store.RoleJunk: iconJunk, store.RoleTrash: iconTrash}

// mailboxName is how the sidebar and the title name a mailbox.
func mailboxName(b store.Mailbox) string {
	switch b.Role {
	case store.RoleInbox:
		return locales.ViewInbox()
	case store.RoleFlagged:
		return locales.ViewStarred()
	case store.RoleDrafts:
		return locales.ViewDrafts()
	case store.RoleSent:
		return locales.ViewSent()
	case store.RoleArchive:
		return locales.ViewArchive()
	case store.RoleAll:
		return locales.ViewAllMail()
	case store.RoleJunk:
		return locales.ViewSpam()
	case store.RoleTrash:
		return locales.ViewTrash()
	}
	if isSnooze(b) {
		return locales.ViewSnoozed()
	}
	return b.Leaf()
}

// sorted orders an account's mailboxes: those of a role first, then the
// others by name, each after its parent.
func sorted(boxes []store.Mailbox) []store.Mailbox {
	out := slices.Clone(boxes)
	loc := i18n.Locale()
	// Snoozed comes after the inbox.
	rank := func(b store.Mailbox) int {
		if isSnooze(b) {
			return 1
		}
		return 2 * roleOrder[b.Role]
	}
	slices.SortStableFunc(out, func(x, y store.Mailbox) int {
		if d := rank(x) - rank(y); d != 0 {
			return d
		}
		return compareNames(loc, x.Name, y.Name)
	})
	return out
}

// navBox is what the sidebar shows of a mailbox, which its item is made
// of.
type navBox struct {
	id    int64
	name  string
	icon  *ui.SVG
	depth int
}

func (a *App) sidebar() {
	kit.SidebarHeader("Fumi", "")
	ui.Show(func() bool { return len(a.shownAccounts.Get().List) > 0 }, func() {
		ui.Row().Style(s.Padding(0, 12, 8)).Children(func() {
			ui.PrimaryButton(locales.Compose()).Key("compose").Style(s.Grow(1)).Tooltip("C").OnClick(a.compose)
		})
	})
	// A search looks through the whole account: no mailbox is chosen.
	shown := ui.NewSignal(a.nav.Peek())
	ui.Watch(func() string {
		if q := a.list.source().query; q != "" && a.nav.Get() != navSaved+q {
			return ""
		}
		return a.nav.Get()
	}, func(nav, _ string) { shown.Set(nav) })
	ui.Sidebar(shown, func() {
		// Any account may subscribe to calendars, even one whose own the
		// app does not read.
		ui.Show(func() bool {
			return len(a.shownAccounts.Get().List) > 0 || len(a.shownSettings.Get().Subscriptions) > 0
		}, func() {
			kit.NavItem(shown, navCalendar, iconCalendar, locales.ViewCalendar(), nil)
		})
		ui.Show(func() bool { return len(a.shownAccounts.Get().List) > 1 }, func() {
			ui.SidebarSection(locales.ViewAllAccounts(), a.section(navAll), func() {
				ui.For(a.unifiedShown, func(role string) string { return role }, func(role string) {
					a.unifiedItem(shown, role)
				})
			}).Key(navAll)
		})
		ui.For(func() []config.Account { return a.shownAccounts.Get().List }, func(acc config.Account) string { return acc.ID }, func(acc config.Account) {
			ui.SidebarSection(acc.Label(), a.section(acc.ID), func() {
				a.accountTrouble(acc.ID)
				ui.For(func() []navBox { return a.navBoxes(acc.ID) }, func(b navBox) int64 { return b.id }, func(b navBox) {
					a.mailboxItem(shown, b)
				})
			}).Key(acc.ID)
		})
		a.savedNav(shown)
		ui.Show(func() bool { return a.waiting() > 0 }, func() {
			kit.NavItem(shown, navOutbox, iconSend, locales.ViewOutbox(), func() { badge(a.waiting) })
		})
	}).Style(s.Grow(1), s.Background(s.Transparent)).OnChange(func() {
		if a.list.source().query != "" {
			a.endSearch()
		}
		a.choose(shown.Peek())
	})
	a.statusFoot()
}

// section is whether a section of the sidebar is open, as the user left
// it the last time.
func (a *App) section(id string) *ui.Signal[bool] {
	open, ok := a.open[id]
	if !ok {
		open = ui.NewSignal(!slices.Contains(a.settings.Folded, id))
		a.open[id] = open
	}
	ui.Watch(open.Get, func(on, _ bool) {
		if folded := slices.Contains(a.settings.Folded, id); folded != on {
			return
		}
		if on {
			a.settings.Folded = slices.DeleteFunc(slices.Clone(a.settings.Folded), func(f string) bool { return f == id })
		} else {
			a.settings.Folded = append(slices.Clone(a.settings.Folded), id)
		}
		a.saveSettings()
	})
	return open
}

// badge shows a count beside a sidebar's item while it is not zero.
func badge(n func() int) {
	ui.Show(func() bool { return n() > 0 }, func() {
		kit.Figure(ui.Badge(func() string { return strconv.Itoa(n()) }))
	})
}

// waiting counts the messages of the outbox the sidebar tells of: those
// the user can no longer take back.
func (a *App) waiting() int { return len(a.outgoing.Get()) - a.undoing.Len() }

// navBoxes are the mailboxes of an account the sidebar lists.
func (a *App) navBoxes(account string) []navBox {
	var out []navBox
	for _, b := range sorted(a.boxes.Get()[account]) {
		if b.NoSelect {
			continue
		}
		nb := navBox{id: b.ID, name: mailboxName(b), icon: boxIcon(b)}
		if b.Role == "" {
			nb.depth = b.Depth()
		}
		out = append(out, nb)
	}
	return out
}

// mailboxItem is a mailbox's item of the sidebar.
func (a *App) mailboxItem(shown *ui.Signal[string], b navBox) {
	id := "m" + strconv.FormatInt(b.id, 10)
	box := func() store.Mailbox {
		got, _ := a.mailbox(id)
		return got
	}
	item := kit.NavItem(shown, id, b.icon, b.name, func() {
		badge(func() int { return boxBadge(box()) })
	})
	item.ContextMenu(func(m *ui.Menu) { a.mailboxMenu(m, box()) })
	a.dropTarget(item, b.id)
	if b.depth > 0 {
		item.Style(s.PaddingStart(float32(12 * b.depth)))
	}
}

// boxBadge is the count a mailbox's item shows: the unread mail of an
// inbox, an archive and the user's folders, and every draft of Drafts.
func boxBadge(b store.Mailbox) int {
	switch b.Role {
	case store.RoleInbox, store.RoleArchive, "":
		return b.Unread
	case store.RoleDrafts:
		return b.Threads
	}
	return 0
}

// unifiedRoles are the lists of every account's, in the sidebar's order.
var unifiedRoles = []string{store.RoleInbox, roleSnoozed, store.RoleFlagged, store.RoleDrafts, store.RoleSent,
	store.RoleArchive, store.RoleJunk, store.RoleTrash}

// unifiedBox returns the mailbox of an account that a list of every
// account's of role shows. Archive is All Mail where there is no Archive,
// as archiving moves there.
func unifiedBox(boxes []store.Mailbox, role string) (store.Mailbox, bool) {
	if role == roleSnoozed {
		return snoozeBoxOf(boxes)
	}
	of := func(role string) int {
		return slices.IndexFunc(boxes, func(b store.Mailbox) bool { return b.Role == role && !b.NoSelect })
	}
	i := of(role)
	if i < 0 && role == store.RoleArchive {
		i = of(store.RoleAll)
	}
	if i < 0 {
		return store.Mailbox{}, false
	}
	return boxes[i], true
}

// unifiedBoxes are the mailboxes of every account a list of role shows.
func (a *App) unifiedBoxes(role string) []store.Mailbox {
	boxes := a.boxes.Get()
	var out []store.Mailbox
	for _, acc := range a.shownAccounts.Get().List {
		if b, ok := unifiedBox(boxes[acc.ID], role); ok {
			out = append(out, b)
		}
	}
	return out
}

// unifiedShown are the lists of every account's the sidebar shows: those
// of a role some account has a mailbox of, and Starred, of any.
func (a *App) unifiedShown() []string {
	var out []string
	for _, role := range unifiedRoles {
		if role == store.RoleFlagged || len(a.unifiedBoxes(role)) > 0 {
			out = append(out, role)
		}
	}
	return out
}

// roleName names a list of every account's.
func roleName(role string) string {
	if role == roleSnoozed {
		return locales.ViewSnoozed()
	}
	return mailboxName(store.Mailbox{Role: role})
}

// unifiedItem is the sidebar's item of a list of every account's.
func (a *App) unifiedItem(shown *ui.Signal[string], role string) {
	icon := roleIcons[role]
	if role == roleSnoozed {
		icon = iconClock
	}
	item := kit.NavItem(shown, navAll+role, icon, roleName(role), func() {
		badge(func() int {
			n := 0
			for _, b := range a.unifiedBoxes(role) {
				n += boxBadge(b)
			}
			return n
		})
	})
	if role == store.RoleFlagged {
		return
	}
	item.ContextMenu(func(m *ui.Menu) {
		boxes := a.unifiedBoxes(role)
		// An inbox's count is of its Important tab alone.
		unread := role == store.RoleInbox
		for _, b := range boxes {
			unread = unread || b.Unread > 0
		}
		m.Item(locales.FoldersMarkAllRead()).Disabled(!unread).OnClick(func() {
			for _, b := range boxes {
				a.markMailboxRead(b)
			}
		})
	})
}

// trouble is what an account's section says while its mail cannot be
// checked: why, and what to do about it.
type trouble struct {
	word, tip string
	failed    bool // the sign-in failed; else the server can't be reached
}

func (a *App) troubleOf(id string) trouble {
	// Engines start and stop as the accounts change.
	a.shownAccounts.Get()
	r := a.engines[id]
	if r == nil {
		return trouble{}
	}
	var t trouble
	st := r.status.Get()
	switch st.State {
	case backend.Offline:
		t.word = locales.ViewOffline()
	case backend.Failed:
		t.word, t.failed = locales.ViewSignInFailed(), true
	default:
		return trouble{}
	}
	if st.Err != nil {
		t.tip = errorText(st.Err)
	}
	return t
}

var troubleButton = s.Of(s.Padding(2, 6), s.FontSize(12), s.Background(s.Transparent), s.BorderWidth(0), s.BorderColor(s.Transparent),
	s.TextColor(s.Palette.Accent), s.NoShrink(true), s.Hover(s.Background(s.Palette.Accent.Alpha(.1))))

// accountTrouble says at the top of an account's section of the sidebar
// why its mail is not being checked, with what fixes it, as Flectar's:
// trying again, signing in again, or the server settings.
func (a *App) accountTrouble(id string) {
	ui.DynamicOn(func() trouble { return a.troubleOf(id) }, func(t trouble) {
		if t.word == "" {
			return
		}
		ui.Row().Key("trouble").Style(s.Padding(2, 8, 6, 12), s.Gap(8), s.Align(s.Center)).Tooltip(t.tip).Children(func() {
			ui.Box().Style(statusDot, s.Background(s.Palette.Danger))
			ui.Text(t.word).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(12), s.TextColor(s.Palette.Danger))
			acc, _ := a.account(id)
			switch {
			case !t.failed:
				kit.Button(locales.ReaderRetry()).Key("retry").Style(troubleButton).OnClick(func() {
					if r := a.engines[id]; r != nil {
						r.engine.Wake()
					}
				})
			case acc.Kind != config.KindIMAP:
				kit.Button(locales.SignInAgain()).Key("signin").Style(troubleButton).Disabled(func() bool { return a.signing.Get() != "" }).OnClick(func() {
					a.signIn(acc.Kind, id)
				})
			default:
				kit.Button(locales.SettingsServersButton()).Key("servers").Style(troubleButton).OnClick(func() {
					if acc, ok := a.account(id); ok {
						a.editServers(acc)
					}
				})
			}
		})
	})
}

// footStatus is what the sidebar's foot says of the engines.
type footStatus struct {
	word, tip string
	color     s.Color
}

// footStatus is the state of the account that fares worst.
func (a *App) footStatus() footStatus {
	var out footStatus
	worst := -1
	for _, acc := range a.shownAccounts.Get().List {
		r := a.engines[acc.ID]
		if r == nil {
			continue
		}
		st := r.status.Get()
		rank, w, col := 0, locales.ViewSynced(), s.Palette.Success
		switch st.State {
		case backend.Connecting, backend.Syncing:
			rank, w, col = 1, locales.ViewSyncing(), s.Palette.Warning
		case backend.Offline:
			rank, w, col = 2, locales.ViewOffline(), s.Palette.Danger
		case backend.Failed:
			rank, w, col = 3, locales.ViewSignInFailed(), s.Palette.Danger
		}
		if rank > worst {
			worst, out = rank, footStatus{word: w, color: col}
			if st.Err != nil {
				out.tip = locales.ViewAccountError(acc.Label(), errorText(st.Err))
			}
		}
	}
	return out
}

var (
	settingsChosen = s.Of(s.Background(s.Palette.Accent.Alpha(.12)), s.TextColor(s.Palette.Accent))
	statusDot      = s.Of(s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true), kit.Tint)
)

// statusFoot says at the sidebar's foot what the engines are doing.
func (a *App) statusFoot() {
	status := ui.NewMemo(a.footStatus)
	ui.Row().Style(s.Padding(4, 12, 0), s.Gap(8), s.Align(s.Center), s.MinHeight(36)).Children(func() {
		ui.Show(func() bool { return status.Get().word != "" }, func() {
			ui.Row().Key("status").Style(s.Gap(8), s.Align(s.Center), s.Grow(1)).Tooltip(func() string { return status.Get().tip }).Children(func() {
				ui.Box().Style(statusDot, s.Background(func() s.Color { return status.Get().color }))
				kit.Muted(func() string { return status.Get().word })
			})
		}, func() { ui.Spacer() })
		kit.IconButton("settings", iconSettings, locales.ViewSettings(), "").
			Style(s.When(func() bool { return a.nav.Get() == navSettings }, settingsChosen)).OnClick(a.openSettings)
	})
}

// page names what the page beside the sidebar shows.
type page int

const (
	pageMail page = iota
	pageSettings
	pageOutbox
	pageCalendar
	pageNoAccounts
)

func (a *App) shownPage() page {
	switch nav := a.nav.Get(); {
	case nav == navSettings:
		return pageSettings
	case nav == navOutbox:
		return pageOutbox
	case nav == navCalendar:
		return pageCalendar
	case len(a.shownAccounts.Get().List) == 0:
		return pageNoAccounts
	}
	return pageMail
}

func (a *App) page() {
	ui.DynamicOn(a.shownPage, func(p page) {
		switch p {
		case pageSettings:
			a.settingsPage()
		case pageOutbox:
			a.outboxPage()
		case pageCalendar:
			a.calendarPage()
		case pageNoAccounts:
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Row().Style(kit.TopPadding(kit.PageSide, 0, kit.PageSide)).DragWindow().Children(func() { kit.Title("Fumi") })
				kit.Empty(iconMail, locales.ViewNoAccounts(), "", func() {
					ui.PrimaryButton(locales.ViewAddAccount()).OnClick(a.form.start)
				})
			})
		default:
			// The reader keeps room for a thread's toolbar and headers; the
			// list gives it up first.
			width := ui.NewSignal(a.settings.ListWidth)
			ui.Watch(width.Get, func(w, _ float32) { a.settings.ListWidth = w })
			ui.Split(width, a.listPane, a.readerPane).Limits(ui.SplitLimits{FirstMin: 300, SecondMin: 400}).Style(s.Width(s.Fill), s.Height(s.Fill))
		}
	})
}

// listTitle names what the list shows.
func (a *App) listTitle() string {
	switch src := a.list.source(); {
	case src.query != "" && a.nav.Get() == navSaved+src.query:
		for _, sv := range a.shownSettings.Get().Searches {
			if sv.Query == src.query {
				return sv.Name
			}
		}
		return locales.ViewSearchResults()
	case src.query != "":
		return locales.ViewSearchResults()
	case src.unified:
		return roleName(src.role)
	}
	if b, ok := a.mailbox(a.nav.Get()); ok {
		return mailboxName(b)
	}
	return "Fumi"
}

func (a *App) listPane() {
	c := ui.Current()
	l := &a.list
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(kit.TopPadding(12, 8, kit.PageSide), s.Gap(8), s.Align(s.Center)).DragWindow().Children(func() {
			kit.Title(a.listTitle).Style(s.Grow(1))
			ui.Show(func() bool { return len(l.threads.Get()) > 0 }, func() {
				all := ui.NewSignal(ui.CheckOff)
				ui.Watch(func() ui.CheckState {
					switch n := l.picks.Len(); {
					case !l.checked():
						return ui.CheckOff
					case n == len(l.threads.Get()):
						return ui.CheckOn
					}
					return ui.CheckMixed
				}, func(st, _ ui.CheckState) { all.Set(st) })
				kit.CheckboxState(all, "").Key("check-all").Label(locales.ViewSelectAll()).Tooltip(locales.ViewSelectAll()).
					OnChange(func() { l.checkAll(all.Peek() == ui.CheckOn) })
				kit.IconButton("read-all", iconCheckAll, locales.ViewMarkAllRead(), locales.ViewMarkAllRead()).OnClick(a.markAllRead)
			})
			a.filterButton()
			kit.IconButton("refresh", iconRefresh, locales.ViewRefresh(), "").OnClick(a.refresh)
		})
		ui.Row().Style(s.Padding(0, 16, 8, kit.PageSide)).Children(func() {
			field := kit.SuggestField(a.typed, locales.SearchClear(), a.searchSuggestions, a.applySearch).Placeholder(locales.ViewSearchMail()).OnChange(func() {
				if a.searching != nil {
					a.searching()
				}
				a.searching = c.After(searchDelay, a.applySearch)
				a.lookUpPeople()
			})
			field.Label(locales.ViewSearchMail()).Style(s.Grow(1))
			a.searchField = field
			a.syntaxButton()
		})
		a.unansweredList()
		ui.Show(func() bool { return a.typed.Get() != "" || l.source().query != "" }, a.searchChips)
		ui.Show(func() bool {
			src := l.source()
			return src.inbox && src.query == "" && !a.shownSettings.Get().OneInbox
		}, a.tabBar)
		a.emptyRow()
		a.threadRows()
	})
}

// refresh asks the servers of the accounts the list shows for new mail.
func (a *App) refresh() {
	src := a.list.src.Peek()
	b, hasBox := a.mailbox(a.nav.Peek())
	for id, r := range a.engines {
		if src.unified || (hasBox && id == b.Account) {
			r.engine.Wake()
		}
	}
}

// filterButton narrows the list to unread, starred or attached mail, as
// Mimestream's list filter does; it is in the accent while one is on.
func (a *App) filterButton() {
	l := &a.list
	on := func() bool { return l.source().filter != store.FilterNone }
	kit.IconButton("filter", iconFilter, locales.ViewFilter(), "").
		Style(s.When(on, s.TextColor(s.Palette.Accent))).
		Menu(func(m *ui.Menu) {
			cur := l.src.Peek().filter
			for _, f := range []store.ListFilter{store.FilterNone, store.FilterUnread, store.FilterStarred, store.FilterAttachments} {
				m.Item(filterName(f)).Radio(cur == f).OnClick(func() { a.setFilter(f) })
			}
		})
}

func filterName(f store.ListFilter) string {
	switch f {
	case store.FilterUnread:
		return locales.ViewFilterUnread()
	case store.FilterStarred:
		return locales.ViewFilterStarred()
	case store.FilterAttachments:
		return locales.ViewFilterAttachments()
	}
	return locales.ViewFilterAll()
}

// setFilter shows the list through f, keeping the thread open if it
// stays, and keeps f for the sidebar's choice for the session.
func (a *App) setFilter(f store.ListFilter) {
	l := &a.list
	src := l.src.Peek()
	if src.filter == f {
		return
	}
	a.filters[a.nav.Peek()] = f
	src.filter = f
	l.refine(src)
	l.keep = a.reader.thread.Peek()
	a.reload()
}

// applySearch shows what the search typed finds, keeping the thread open
// if it is among it.
func (a *App) applySearch() {
	if a.searching != nil {
		a.searching()
		a.searching = nil
	}
	l := &a.list
	src := l.src.Peek()
	if typed := a.typed.Peek(); typed != src.query {
		src.query, src.server = typed, false
		l.refine(src)
		l.keep = a.reader.thread.Peek()
		a.reload()
	}
}

// emptyLabel offers to delete for good what the trash or the junk holds,
// as Gmail's. Gmail's trash empties itself.
func (a *App) emptyLabel() string {
	l := &a.list
	b, ok := a.mailbox(a.nav.Get())
	if !ok || l.source().query != "" || len(l.threads.Get()) == 0 {
		return ""
	}
	switch {
	case b.Role == store.RoleJunk:
		return locales.ViewEmptySpam()
	case b.Role == store.RoleTrash && a.canIn(verbDelete, b.Account, b.ID):
		return locales.ViewEmptyTrash()
	}
	return ""
}

func (a *App) emptyRow() {
	ui.Show(func() bool { return a.emptyLabel() != "" }, func() {
		ui.Row().Key("empty").Style(s.Padding(0, 16, 8, kit.PageSide-8)).Children(func() {
			textButton("empty-box", a.emptyLabel).OnClick(func() {
				b, _ := a.mailbox(a.nav.Peek())
				a.askConfirm(slices.Clone(a.list.threads.Peek()), mailboxName(b))
			})
		})
	})
}

// listShows is what the list shows instead of rows, or the rows.
type listShows int

const (
	listRows listShows = iota
	listLoading
	listNoResults
	listSyncing
	listEmpty
	listFiltered
)

func (a *App) listShows() listShows {
	l := &a.list
	switch {
	case !l.loaded.Get():
		return listLoading
	case len(l.threads.Get()) > 0:
		return listRows
	case l.source().query != "":
		return listNoResults
	case l.source().filter != store.FilterNone:
		return listFiltered
	}
	if b, ok := a.mailbox(a.nav.Get()); ok && a.syncing(b.Account) {
		return listSyncing
	}
	return listEmpty
}

// opening is what decides that the reader opens the thread chosen.
type opening struct {
	chosen, opened int64
	checked        bool
}

func (a *App) threadRows() {
	l := &a.list
	ui.DynamicOn(a.listShows, func(shows listShows) {
		switch shows {
		case listLoading:
			ui.Column().Style(s.Grow(1), s.Padding(24), s.Align(s.Center)).Children(func() { ui.Spinner().Label(locales.Loading()) })
			return
		case listNoResults:
			kit.Empty(iconSearch, locales.ViewNoResults(), "", a.serverSearchRow)
			return
		case listSyncing:
			kit.Empty(iconInbox, locales.ViewSyncing(), "", nil)
			return
		case listEmpty:
			kit.Empty(iconInbox, locales.ViewEmpty(), "", nil)
			return
		case listFiltered:
			kit.Empty(iconFilter, locales.ViewFilterEmpty(), "", func() {
				kit.Button(locales.ViewShowAll()).OnClick(func() { a.setFilter(store.FilterNone) })
			})
			return
		}
		// Sent and Drafts say whom their mail goes to, as Gmail's.
		role := ui.Untrack(func() string {
			if src := l.source(); src.unified {
				return src.role
			}
			got, _ := a.mailbox(a.nav.Get())
			return got.Role
		})
		outgoing := role == store.RoleSent || role == store.RoleDrafts
		ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			list := ui.List(l.threads, func(id int64) int64 { return id }, func(id int64, _ ui.ListRow) { a.threadRow(id, outgoing) }).
				Select(l.chosen).SelectMany(l.picks).
				// The chosen row is tinted with the accent, as the sidebar's
				// item, rather than filled with it.
				SelectionColor(s.Palette.Accent.Alpha(.14)).
				RowStyle(s.Hover(s.Background(s.Palette.SurfaceHover))).
				// A right-click acts on its row without opening it, as in
				// Gmail.
				MenuKeepsSelection().
				// A double click or Enter opens the thread in a window of its
				// own, as in Outlook.
				OnActivate(a.openApart).
				RowLabel(func(id int64) string { return l.rowOf(id).Subject }).
				DragRows(func(rows []int) any {
					threads := l.threads.Peek()
					d := threadDrag{}
					for _, i := range rows {
						d.threads = append(d.threads, threads[i])
					}
					return d
				}).
				Style(s.Grow(1), s.Padding(0, 8, 8, 8))
			list.Key("threads")
			l.view = list
		})
		ui.WatchFunc(l.choice, func(now, _ choice) { l.clicked(now) }, sameChoice)
		// Choosing several threads opens none of them, which would mark it
		// read.
		ui.Watch(func() opening { return opening{l.chosen.Get(), l.opened.Get(), l.checked()} }, func(o, _ opening) {
			if o.chosen == 0 || o.chosen == o.opened || o.checked || !slices.Contains(l.threads.Peek(), o.chosen) {
				return
			}
			l.opened.Set(o.chosen)
			account, mailbox := a.scopeOf(o.chosen)
			a.openThread(account, o.chosen, mailbox)
		})
	})
}

var (
	unreadDot  = s.Of(s.Width(8), s.Height(8), s.Radius(4), s.Margin(6, 0, 0, 0), s.NoShrink(true))
	accountBar = s.Of(s.Position(s.Absolute), s.Left(2), s.Top(12), s.Bottom(12), s.Width(3), s.Radius(2))
	rowFigure  = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	rowIcon    = s.Of(s.Width(13), s.Height(13))
)

// threadRow is the row of a thread in the list.
func (a *App) threadRow(id int64, outgoing bool) {
	c := ui.Current()
	l := &a.list
	r := l.row(id)
	if !l.fresh[id] {
		a.needRow(id)
	}
	unified := l.src.Peek().unified
	owner := l.owners[id]
	radius := ui.Untrack(func() float32 { return c.Theme().Radius })
	// The actions over a row hovered take the room of what they hide.
	hover := ui.NewSignal(false)
	room := func() float32 {
		if hover.Get() {
			return 128
		}
		return 0
	}
	weight := func() s.Weight {
		if r.Get().Unread {
			return 600
		}
		return 400
	}
	line := ui.Row().Style(s.Padding(10, 12), s.Gap(8), s.Align(s.Start), s.Radius(radius)).OnHover(hover.Set)
	line.ContextMenu(func(m *ui.Menu) { a.rowMenu(m, a.menuThreads(id)) })
	line.Children(func() {
		var short string
		if unified {
			if acc, ok := ui.Untrack(func() accountChoice { acc, ok := a.account(owner.account); return accountChoice{acc, ok} }).get(); ok {
				if acc.Color != "" {
					ui.Box().Style(accountBar, s.Background(s.Hex(acc.Color)))
				}
				short = acc.Short
			}
		}
		on := ui.NewSignal(false)
		ui.Watch(func() bool { return l.checked() && l.picks.Has(id) }, func(v, _ bool) { on.Set(v) })
		kit.Checkbox(on, "").Key("check").Label(func() string { return locales.ViewSelectThread(subjectOf(r.Get())) }).Style(s.NoShrink(true)).
			OnChange(func() { l.check(id, on.Peek(), c.Modifiers()&ui.Shift != 0) })
		ui.Box().Style(unreadDot, s.Background(func() s.Color {
			if r.Get().Unread {
				return s.Palette.Accent
			}
			return s.Transparent
		}))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Baseline), s.PaddingEnd(room)).Children(func() {
				ui.Text(func() string {
					row := r.Get()
					if outgoing && len(row.To) > 0 {
						return locales.ViewTo(strings.Join(names(row.To), ", "))
					}
					return senders(row.Senders)
				}).Style(s.SingleLine(true), s.MinWidth(0), s.FontWeight(weight), s.TextColor(s.Palette.Text))
				ui.Show(func() bool { return r.Get().Draft }, func() {
					ui.Text(locales.ViewDraft()).Style(s.TextColor(s.Palette.Warning), s.NoShrink(true))
				})
				ui.Show(func() bool { return r.Get().Count > 1 }, func() {
					kit.Figure(ui.Text(func() string { return strconv.Itoa(r.Get().Count) }).Style(rowFigure)).Style(s.NoShrink(true))
				})
				ui.Spacer()
				if short != "" {
					ui.Text(short).Style(rowFigure, s.SingleLine(true), s.MaxWidth(96), s.NoShrink(true)).Hidden(hover)
				}
				ui.Show(func() bool { _, ok := l.until.Get()[id]; return ok }, func() {
					// Snoozed shows when the thread comes back instead of its date.
					kit.Figure(ui.Text(func() string { return scheduleText(l.until.Get()[id], time.Now()) }).Style(rowFigure, s.TextColor(s.Palette.Warning))).
						Style(s.NoShrink(true)).Label(func() string { return locales.ViewSnoozedUntil(scheduleText(l.until.Get()[id], time.Now())) }).Hidden(hover)
				}, func() {
					kit.Figure(ui.Text(func() string { return shortDate(r.Get().Date, time.Now()) }).Style(rowFigure)).Style(s.NoShrink(true)).Hidden(hover)
				})
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.PaddingEnd(room)).Children(func() {
				ui.Text(func() string { return subjectOf(r.Get()) }).Style(s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.FontWeight(weight), s.TextColor(s.Palette.Text))
				ui.Show(func() bool { row := r.Get(); return row.Attachments && len(row.Files) == 0 }, func() {
					ui.Icon(iconPaperclip).Style(rowIcon, s.TextColor(s.Palette.TextMuted)).Label(locales.ViewHasAttachment()).Hidden(hover)
				})
				ui.Show(func() bool { return r.Get().Flagged }, func() {
					ui.Icon(iconStarred).Style(rowIcon, s.TextColor(s.Palette.Text)).Label(locales.ViewIsStarred()).Hidden(hover)
				})
			})
			ui.Text(func() string { return r.Get().Snippet + " " }).Style(rowFigure, s.SingleLine(true))
			a.rowChips(r)
		})
		ui.Show(hover, func() { a.rowActions(id, r) })
	})
}

var (
	chipLook = s.Of(s.Padding(2, 8), s.Gap(4), s.Align(s.Center), s.Radius(999), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.MinWidth(0), s.FontSize(12), s.TextColor(s.Palette.Text))
	chipIcon = s.Of(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
)

// filesChip is what a row says of the files of its thread: the first's
// name, and how many others there are.
type filesChip struct {
	first string
	more  int
}

// rowChips shows below a row's text the sign-in code its latest message
// gives, which a click copies, and the files the thread carries, as
// Gmail's chips: a click opens the first, and the count lists them all.
func (a *App) rowChips(r *ui.Signal[store.ThreadRow]) {
	code := ui.NewMemo(func() string { row := r.Get(); return signInCode(row.Subject, row.Snippet) })
	files := ui.NewMemo(func() filesChip {
		row := r.Get()
		if len(row.Files) == 0 {
			return filesChip{}
		}
		return filesChip{row.Files[0].Name, len(row.Files) - 1}
	})
	chip := s.Of(chipLook, s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)))
	ui.Show(func() bool { return code.Get() != "" || files.Get().first != "" }, func() {
		ui.Row().Key("chips").Style(s.Gap(6), s.Align(s.Center), s.Margin(4, 0, 0, 0), s.MinWidth(0)).Children(func() {
			ui.Show(func() bool { return code.Get() != "" }, func() {
				label := func() string { return locales.ViewCopyCode(code.Get()) }
				kit.Button("").Key("code").Label(label).Tooltip(label).Style(chip, s.NoShrink(true)).Children(func() {
					ui.Icon(iconKey).Style(chipIcon)
					ui.Text(code).Style(s.FontWeight(600))
				}).OnClick(func() {
					ui.Current().Clipboard().SetText(code.Peek())
					a.toast(func() ui.Toast { return ui.Toast{Title: locales.ViewCodeCopied()} })
				})
			})
			ui.Show(func() bool { return files.Get().first != "" }, func() {
				label := func() string { return locales.ReaderOpenAttachment(files.Get().first) }
				first := func() store.File { return r.Peek().Files[0] }
				getting := func() bool {
					fs := r.Get().Files
					return len(fs) > 0 && a.reader.getting.Has(fileKey(fs[0]))
				}
				kit.Button("").Key("file").Label(label).Tooltip(label).Disabled(getting).Style(chip).Children(func() {
					ui.Show(getting, func() { ui.Spinner().Style(chipIcon) }, func() { ui.Icon(iconPaperclip).Style(chipIcon) })
					ui.Text(func() string { return files.Get().first }).Style(s.SingleLine(true), s.MinWidth(0), s.MaxWidth(200))
				}).OnClick(func() { a.rowFile(first(), false) }).
					ContextMenu(func(m *ui.Menu) { a.fileMenu(m, first()) })
				ui.Show(func() bool { return files.Get().more > 0 }, func() {
					more := func() string { return locales.ViewMoreFiles(files.Get().more) }
					kit.Button("").Key("files").Label(more).Tooltip(more).Style(chip, s.NoShrink(true)).Children(func() {
						ui.Text(func() string { return "+" + strconv.Itoa(files.Get().more) }).Style(s.TextColor(s.Palette.TextMuted))
					}).Menu(func(m *ui.Menu) {
						for _, f := range r.Peek().Files {
							m.Submenu(f.Name, func(m *ui.Menu) { a.fileMenu(m, f) })
						}
					})
				})
			})
		})
	})
}

// fileMenu is what can be done with a file a row shows.
func (a *App) fileMenu(m *ui.Menu, f store.File) {
	m.Item(locales.ReaderOpen()).OnClick(func() { a.rowFile(f, false) })
	m.Item(locales.ReaderSaveAs()).OnClick(func() { a.rowFile(f, true) })
}

// fileKey names a file as the reader's attachments do, so that a file
// being fetched shows so in both.
func fileKey(f store.File) string { return fmt.Sprintf("%d/%v", f.Message, f.Path) }

// rowFile opens a file a row shows, or saves it, from the message it came
// with.
func (a *App) rowFile(f store.File, save bool) {
	m, ok, err := a.store.Message(f.Message)
	i := slices.IndexFunc(m.Structure.Attachments, func(p mailmime.Part) bool { return slices.Equal(p.Path, f.Path) })
	if err != nil || !ok || i < 0 {
		a.fail(func() string { return locales.ViewFileGone(f.Name) })
		return
	}
	p := m.Structure.Attachments[i]
	if save {
		a.saveAttachment(m, p, fileKey(f), f.Name)
	} else {
		a.openAttachment(m, p, fileKey(f), f.Name)
	}
}

// accountChoice is an account looked up, if it is there.
type accountChoice struct {
	acc config.Account
	ok  bool
}

func (c accountChoice) get() (config.Account, bool) { return c.acc, c.ok }

// rowActions are the actions over a row of the list the pointer is on,
// as Gmail's.
func (a *App) rowActions(id int64, r *ui.Signal[store.ThreadRow]) {
	threads := []int64{id}
	can := func(v verb) bool { return ui.Untrack(func() bool { return a.canAll(v, a.groups(threads)) }) }
	do := func(v verb) func() { return func() { a.act(v, threads, 0) } }
	ui.Row().Key("actions").Style(s.Position(s.Absolute), s.Right(10), s.Top(19), s.Gap(2)).Children(func() {
		if can(verbArchive) {
			rowButton("archive", iconArchive, locales.Archive()).OnClick(do(verbArchive))
		}
		if can(verbDelete) {
			rowButton("delete", iconTrash, locales.Delete()).OnClick(do(verbDelete))
		}
		ui.Show(func() bool { return r.Get().Unread }, func() {
			rowButton("read", iconMailOpen, locales.MarkRead()).OnClick(do(verbRead))
		}, func() {
			rowButton("read", iconMail, locales.MarkUnread()).OnClick(do(verbUnread))
		})
		ui.Show(func() bool { return r.Get().Flagged }, func() {
			rowButton("star", iconStarred, locales.Unstar()).OnClick(do(verbStar))
		}, func() {
			rowButton("star", iconStar, locales.Star()).OnClick(do(verbStar))
		})
		if can(verbUnsnooze) {
			rowButton("unsnooze", iconInbox, locales.Unsnooze()).OnClick(do(verbUnsnooze))
		}
		if can(verbSnooze) {
			rowButton("snooze", iconClock, locales.Snooze()).Menu(func(m *ui.Menu) { a.snoozeMenu(m, threads) })
		}
	})
}

var (
	rowButtonLook = s.Of(s.Padding(4), s.Background(s.Transparent), s.BorderWidth(0), s.BorderColor(s.Transparent),
		s.Hover(s.Background(s.Palette.Text.Alpha(.08))))
	rowButtonIcon  = s.Of(s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted))
	textButtonLook = s.Of(s.Padding(7, 8), s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(s.Transparent), s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))
)

// rowButton is a small icon button over a row of the list.
func rowButton(key string, icon *ui.SVG, label string) ui.Element {
	return kit.Button("").Key(key).Label(label).Tooltip(label).Style(rowButtonLook).Children(func() {
		ui.Icon(icon).Style(rowButtonIcon)
	})
}

// textButton is a button of muted text with no face until the pointer is
// over it, for actions beside a field.
func textButton[V ui.StringValue](key string, label V) ui.Element {
	return kit.Button(label).Key(key).Style(textButtonLook)
}

func subjectOf(r store.ThreadRow) string {
	if r.Thread == 0 {
		return ""
	}
	return subject(r.Subject)
}

// syncing tells an account whose engine has not finished its first sync.
func (a *App) syncing(account string) bool {
	r := a.engines[account]
	if r == nil {
		return false
	}
	st := r.status.Get().State
	return st == backend.Syncing || st == backend.Connecting
}

// fail tells of an error no page shows, in a toast.
func (a *App) fail(say func() string) {
	a.toast(func() ui.Toast { return ui.Toast{Title: say(), Type: "error"} })
}

// toast shows the toast mk makes, made in the language shown, at once or
// as the window opens.
func (a *App) toast(mk func() ui.Toast) {
	if a.c == nil {
		a.toasts = append(a.toasts, mk)
		return
	}
	a.showToast(mk)
}

// closeToast closes the toast of an ID, if it shows.
func (a *App) closeToast(id string) {
	if a.c != nil {
		a.c.CloseToast(id)
	}
}

// showToast shows the toast mk makes, and keeps mk while it shows.
func (a *App) showToast(mk func() ui.Toast) {
	t := mk()
	if t.ID == "" {
		a.toastN++
		t.ID = "fumi-" + strconv.Itoa(a.toastN)
		id, made := t.ID, mk
		mk = func() ui.Toast { t := made(); t.ID = id; return t }
	}
	if a.shown == nil {
		a.shown = map[string]func() ui.Toast{}
	}
	id, closed := t.ID, t.OnClose
	t.OnClose = func() {
		delete(a.shown, id)
		if closed != nil {
			closed()
		}
	}
	a.shown[id] = mk
	a.c.AddToast(t)
}
