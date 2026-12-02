package app

import (
	"slices"
	"strconv"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/store"
)

// searchDelay is how long typing pauses before the list shows what it
// finds.
const searchDelay = 250 * time.Millisecond

func (a *App) view(c *ui.Context) {
	kit.Apply(c)
	a.web.frame++
	kit.Shell(c, func() { a.sidebar(c) }, func() { a.page(c) })
	a.accountDialog(c)
	a.confirmDialog(c)
	a.serverDialog(c)
	a.signatureDialog(c)
	a.identityDialog(c)
	a.unsubscribeDialog(c)
	a.blockDialog(c)
	a.snoozeDialog(c)
	a.folderDialog(c)
	a.folderDeletionDialog(c)
	a.paletteView(c)
	a.shortcuts(c)
	if a.notice != "" {
		c.AddToast(ui.Toast{Title: a.notice, Type: "error"})
		a.notice = ""
	}
	for _, t := range a.toasts {
		c.AddToast(t)
	}
	a.toasts = nil
	for _, id := range a.closing {
		c.CloseToast(id)
	}
	a.closing = nil
}

// roleOrder is the order of an account's mailboxes in the sidebar.
var roleOrder = map[string]int{store.RoleInbox: 0, store.RoleFlagged: 1, store.RoleDrafts: 2, store.RoleSent: 3,
	store.RoleArchive: 4, store.RoleAll: 5, store.RoleJunk: 6, store.RoleTrash: 7, "": 8}

var roleNames = map[string]string{store.RoleInbox: "收件箱", store.RoleFlagged: "已加星标", store.RoleDrafts: "草稿",
	store.RoleSent: "已发送", store.RoleArchive: "归档", store.RoleAll: "所有邮件", store.RoleJunk: "垃圾邮件", store.RoleTrash: "已删除"}

var roleIcons = map[string]*ui.SVG{store.RoleInbox: iconInbox, store.RoleFlagged: iconStar, store.RoleDrafts: iconDraft,
	store.RoleSent: iconSend, store.RoleArchive: iconArchive, store.RoleAll: iconMail, store.RoleJunk: iconJunk, store.RoleTrash: iconTrash}

// mailboxName is how the sidebar and the title name a mailbox.
func mailboxName(b store.Mailbox) string {
	if n, ok := roleNames[b.Role]; ok {
		return n
	}
	return b.Leaf()
}

// sorted orders an account's mailboxes: those of a role first, then the
// others by name, each after its parent.
func sorted(boxes []store.Mailbox) []store.Mailbox {
	out := slices.Clone(boxes)
	// 稍后处理 comes after the inbox.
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
		if x.Name < y.Name {
			return -1
		}
		if x.Name > y.Name {
			return 1
		}
		return 0
	})
	return out
}

func (a *App) sidebar(c *ui.Context) {
	kit.SidebarHeader(c, "Fumi", "")
	if len(a.accounts.List) > 0 {
		ui.Row(c).Padding(0, 12, 8).Children(func() {
			compose := ui.PrimaryButton(c.Key("compose"), "写邮件").Grow(1).Tooltip("C")
			if compose.Clicked() {
				a.compose()
			}
		})
	}
	nav := a.nav
	var menuRun func()
	side := ui.Sidebar(c, &nav, func() {
		if slices.ContainsFunc(a.accounts.List, hasCalendars) {
			kit.NavItem(c.Key(navCalendar), navCalendar, iconCalendar, "日历", a.nav == navCalendar, nil)
		}
		if len(a.accounts.List) > 1 {
			n := a.unread()
			var badge func()
			if n > 0 {
				badge = func() { kit.Figure(ui.Badge(c, strconv.Itoa(n))) }
			}
			kit.NavItem(c.Key(navUnified), navUnified, iconInboxes, "所有收件箱", a.nav == navUnified, badge)
		}
		for _, acc := range a.accounts.List {
			open, ok := a.open[acc.ID]
			if !ok {
				open = new(bool)
				*open = true
				a.open[acc.ID] = open
			}
			ui.SidebarSection(c.Key(acc.ID), acc.Label(), open, func() {
				for _, b := range sorted(a.boxes[acc.ID]) {
					if b.NoSelect {
						continue
					}
					id := "m" + strconv.FormatInt(b.ID, 10)
					icon := boxIcon(b)
					var badge func()
					if b.Unread > 0 && (b.Role == store.RoleInbox || b.Role == "" || b.Role == store.RoleArchive) {
						badge = func() { kit.Figure(ui.Badge(c, strconv.Itoa(b.Unread))) }
					}
					// A search looks through the whole account: no mailbox is chosen.
					item := kit.NavItem(c.Key(id), id, icon, mailboxName(b), a.nav == id && a.list.query == "", badge)
					if item.Clicked() && a.list.query != "" {
						a.endSearch()
						a.choose(id)
					}
					item.ContextMenu(func(m *ui.Menu) { a.mailboxMenu(m, b, &menuRun) })
					a.dropTarget(c, item, b)
					if b.Role == "" && b.Depth() > 0 {
						item.PaddingStart(float32(12 * b.Depth()))
					}
				}
			})
		}
		if waiting := len(a.outgoing) - len(a.undoing); waiting > 0 {
			n := strconv.Itoa(waiting)
			kit.NavItem(c.Key(navOutbox), navOutbox, iconSend, "发件箱", a.nav == navOutbox, func() { kit.Figure(ui.Badge(c, n)) })
		}
	}).Grow(1).Background(ui.Transparent)
	if side.Changed() {
		a.choose(nav)
	}
	if menuRun != nil {
		menuRun()
	}
	a.statusFoot(c)
}

// statusFoot says at the sidebar's foot what the engines are doing.
func (a *App) statusFoot(c *ui.Context) {
	t := c.Theme()
	var color ui.Color
	word, tip := "", ""
	worst := -1
	for _, acc := range a.accounts.List {
		r := a.engines[acc.ID]
		if r == nil {
			continue
		}
		rank, w, col := 0, "已同步", t.Success
		switch r.status.State {
		case backend.Connecting, backend.Syncing:
			rank, w, col = 1, "正在同步", t.Warning
		case backend.Offline:
			rank, w, col = 2, "无法连接", t.Danger
		case backend.Failed:
			rank, w, col = 3, "登录失败", t.Danger
		}
		if rank > worst {
			worst, word, color = rank, w, col
			tip = ""
			if r.status.Err != nil {
				tip = acc.Label() + "：" + errorText(r.status.Err)
			}
		}
	}
	ui.Row(c).Padding(4, 12, 0).Gap(8).AlignItems(ui.Center).MinHeight(36).Children(func() {
		if word != "" {
			status := ui.Row(c.Key("status")).Gap(8).AlignItems(ui.Center).Grow(1).Children(func() {
				ui.Box(c).Size(8, 8).Radius(4).Background(color).Transition(kit.Tint)
				kit.Muted(c, word)
			})
			if tip != "" {
				status.Tooltip(tip)
			}
		} else {
			ui.Spacer(c)
		}
		gear := kit.IconButton(c, "settings", iconSettings, "设置", "")
		if a.nav == navSettings {
			gear.Background(t.Accent.Alpha(.12)).TextColor(t.Accent)
		}
		if gear.Clicked() {
			a.openSettings()
		}
	})
}

func (a *App) page(c *ui.Context) {
	switch {
	case a.nav == navSettings:
		a.settingsPage(c)
	case a.nav == navOutbox:
		a.outboxPage(c)
	case a.nav == navCalendar:
		a.calendarPage(c)
	case len(a.accounts.List) == 0:
		ui.Column(c).Fill().Children(func() {
			ui.Row(c).Padding(kit.Top(c), kit.PageSide, 0).DragWindow().Children(func() { kit.Title(c, "Fumi") })
			kit.Empty(c, iconMail, "还没有邮箱账户", "", func() {
				if ui.PrimaryButton(c, "添加账户").Clicked() {
					a.form.start()
				}
			})
		})
	default:
		// The reader keeps room for a thread's toolbar and headers; the list
		// gives it up first.
		ui.Split(c, &a.settings.ListWidth, func() { a.listPane(c) }, func() { a.readerPane(c) }).Fill().
			SplitLimits(ui.SplitLimits{FirstMin: 300, SecondMin: 400})
	}
}

func (a *App) listPane(c *ui.Context) {
	l := &a.list
	title := "Fumi"
	b, hasBox := a.mailbox(a.nav)
	if hasBox {
		title = mailboxName(b)
	}
	if l.unified {
		title = "所有收件箱"
	}
	if l.query != "" {
		title = "搜索结果"
	}
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).Padding(kit.Top(c), 12, 8, kit.PageSide).Gap(8).AlignItems(ui.Center).DragWindow().Children(func() {
			kit.Title(c, title).Grow(1)
			if len(l.threads) > 0 {
				all := ui.CheckOff
				switch n := l.picks.Len(); {
				case !l.checked():
				case n == len(l.threads):
					all = ui.CheckOn
				default:
					all = ui.CheckMixed
				}
				kit.CheckboxState(c.Key("check-all"), &all, "").Label("全选").Tooltip("全选").OnClick(func() { l.checkAll(all == ui.CheckOn) })
			}
			if len(l.threads) > 0 && kit.IconButton(c, "read-all", iconCheckAll, "全部标为已读", "全部标为已读").Clicked() {
				a.markAllRead()
			}
			if kit.IconButton(c, "refresh", iconRefresh, "刷新", "").Clicked() {
				for id, r := range a.engines {
					if l.unified || (hasBox && id == b.Account) {
						r.engine.Wake()
					}
				}
			}
		})
		ui.Row(c).Padding(0, 16, 8, kit.PageSide).Children(func() {
			search := kit.SearchField(c.Key("search"), &a.typed).Placeholder("搜索邮件").Label("搜索邮件").Grow(1).Bind(&a.searchField)
			if search.Changed() {
				a.typedAt = time.Now()
				c.After(searchDelay)
			}
		})
		if a.typed != "" || l.query != "" {
			a.searchChips(c)
		}
		if l.inbox && l.query == "" && !a.settings.OneInbox {
			a.tabBar(c)
		}
		a.emptyRow(c, hasBox, b)
		if a.typed != l.query && time.Since(a.typedAt) >= searchDelay {
			src := l.source()
			src.query, src.server = a.typed, false
			l.show(src)
			l.keep = a.reader.thread
			a.reload()
		}
		a.threadRows(c, hasBox, b)
	})
}

// emptyRow offers to delete for good what the trash or the junk holds, as
// Gmail's. Gmail's trash empties itself.
func (a *App) emptyRow(c *ui.Context, hasBox bool, b store.Mailbox) {
	l := &a.list
	if !hasBox || l.query != "" || len(l.threads) == 0 {
		return
	}
	label := ""
	switch {
	case b.Role == store.RoleJunk:
		label = "清空垃圾邮件"
	case b.Role == store.RoleTrash && a.canIn(verbDelete, b.Account, b.ID):
		label = "清空已删除"
	default:
		return
	}
	ui.Row(c.Key("empty")).Padding(0, 16, 8, kit.PageSide-8).Children(func() {
		if textButton(c, "empty-box", label).Clicked() {
			a.confirm = confirmation{open: true, threads: slices.Clone(l.threads), box: mailboxName(b)}
		}
	})
}

func (a *App) threadRows(c *ui.Context, hasBox bool, b store.Mailbox) {
	l := &a.list
	t := c.Theme()
	if !l.loaded {
		ui.Column(c).Grow(1).Padding(24).AlignItems(ui.Center).Children(func() { ui.Spinner(c).Label("正在载入") })
		return
	}
	if len(l.threads) == 0 {
		switch {
		case l.query != "":
			kit.Empty(c, iconSearch, "没有找到邮件", "", func() { a.serverSearchRow(c) })
		case hasBox && a.syncing(b.Account):
			kit.Empty(c, iconInbox, "正在同步", "", nil)
		default:
			kit.Empty(c, iconInbox, "这里没有邮件", "", nil)
		}
		return
	}
	l.state.Key = func(i int) any { return l.threads[i] }
	l.state.Selected = &l.chosen
	l.state.Selection = &l.picks
	// A right-click acts on its row without opening it, as in Gmail.
	l.state.MenuKeepsSelection = true
	l.state.Label = func(i int) string { return l.rows[l.threads[i]].Subject }
	l.state.DragRows = func(rows []int) any {
		d := threadDrag{}
		for _, i := range rows {
			d.threads = append(d.threads, l.threads[i])
		}
		return d
	}
	var need []int
	var menuRun func()
	now := time.Now()
	// Sent and Drafts say whom their mail goes to, as Gmail's.
	outgoing := hasBox && (b.Role == store.RoleSent || b.Role == store.RoleDrafts)
	// The chosen row is tinted with the accent, as the sidebar's item, rather
	// than filled with it.
	tinted := *t
	tinted.Accent, tinted.AccentText = t.Accent.Alpha(.14), t.Text
	tinted.InactiveAccent = t.Text.Alpha(.06)
	c.SetTheme(&tinted)
	list := ui.List(c.Key("threads"), &l.state, len(l.threads)).Grow(1).Padding(0, 8, 8, 8)
	list.Rows(func(row ui.ListRow) {
		id := l.threads[row.Index]
		if !l.fresh[id] {
			need = append(need, row.Index)
		}
		r := l.rows[id]
		rc := row.Context
		hover := row.Hovered()
		// The actions over a row hovered take the room of what they hide.
		var room float32
		if hover {
			room = 128
		}
		fg, muted, dot := t.Text, t.TextMuted, t.Accent
		weight := 400
		if r.Unread {
			weight = 600
		}
		line := ui.Row(rc).Padding(10, 12).Gap(8).AlignItems(ui.Start).Radius(t.Radius)
		line.ContextMenu(func(m *ui.Menu) { a.rowMenu(m, a.menuThreads(id), &menuRun) })
		line.Children(func() {
			if l.unified {
				if acc, ok := a.account(l.owners[id].account); ok && acc.Color != "" {
					ui.Box(rc).Absolute().Left(2).Top(12).Bottom(12).Width(3).Radius(2).Background(ui.Hex(acc.Color))
				}
			}
			on := l.checked() && l.picks.Has(id)
			kit.Checkbox(rc.Key("check"), &on, "").Label("选择 " + subjectOf(r)).Shrink(0).OnClick(func() { l.check(id, on, c.Modifiers()&ui.Shift != 0) })
			mark := ui.Box(rc).Size(8, 8).Radius(4).Margin(6, 0, 0, 0).Shrink(0)
			if r.Unread {
				mark.Background(dot)
			}
			ui.Column(rc).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(rc).Gap(6).AlignItems(ui.Baseline).PaddingEnd(room).Children(func() {
					who := senders(r.Senders)
					if outgoing && len(r.To) > 0 {
						who = "收件人：" + strings.Join(names(r.To), ", ")
					}
					ui.Text(rc, who).SingleLine().MinWidth(0).FontWeight(weight).TextColor(fg)
					if r.Draft {
						ui.Text(rc, "草稿").TextColor(t.Warning).Shrink(0)
					}
					if r.Count > 1 {
						kit.Figure(ui.Text(rc, strconv.Itoa(r.Count)).FontSize(12).TextColor(muted)).Shrink(0)
					}
					ui.Spacer(rc)
					if !hover {
						kit.Figure(ui.Text(rc, shortDate(r.Date, now)).FontSize(12).TextColor(muted)).Shrink(0)
					}
				})
				ui.Row(rc).Gap(6).AlignItems(ui.Center).PaddingEnd(room).Children(func() {
					ui.Text(rc, subjectOf(r)).SingleLine().Grow(1).MinWidth(0).FontWeight(weight).TextColor(fg)
					if r.Attachments && !hover {
						ui.Icon(rc, iconPaperclip).Size(13, 13).TextColor(muted).Label("有附件")
					}
					if r.Flagged && !hover {
						ui.Icon(rc, iconStarred).Size(13, 13).TextColor(fg).Label("已加星标")
					}
				})
				ui.Text(rc, r.Snippet+" ").FontSize(12).TextColor(muted).SingleLine()
			})
			if hover {
				a.rowActions(rc, id, r, &menuRun)
			}
		})
	})
	c.SetTheme(t)
	l.clicked()
	// Choosing several threads opens none of them, which would mark it read.
	if l.chosen >= 0 && l.chosen < len(l.threads) && l.threads[l.chosen] != l.opened && !l.checked() {
		l.opened = l.threads[l.chosen]
		account, mailbox := a.scopeOf(l.opened)
		a.openThread(account, l.opened, mailbox)
	}
	a.rowsNeeded(need)
	if menuRun != nil {
		menuRun()
	}
}

// rowActions are the actions over a row of the list the pointer is on,
// as Gmail's. A click acts once the view is built; run gets the time a
// snooze chose, to run once the rows are built.
func (a *App) rowActions(c *ui.Context, id int64, r store.ThreadRow, run *func()) {
	threads := []int64{id}
	groups := a.groups(threads)
	can := func(v verb) bool { return a.canAll(v, groups) }
	do := func(v verb) func() { return func() { a.act(v, threads, 0) } }
	ui.Row(c.Key("actions")).Absolute().Right(10).Top(19).Gap(2).Children(func() {
		if can(verbArchive) {
			rowButton(c, "archive", iconArchive, "归档").OnClick(do(verbArchive))
		}
		if can(verbDelete) {
			rowButton(c, "delete", iconTrash, "删除").OnClick(do(verbDelete))
		}
		if r.Unread {
			rowButton(c, "read", iconMailOpen, "标为已读").OnClick(do(verbRead))
		} else {
			rowButton(c, "read", iconMail, "标为未读").OnClick(do(verbUnread))
		}
		if r.Flagged {
			rowButton(c, "star", iconStarred, "取消星标").OnClick(do(verbStar))
		} else {
			rowButton(c, "star", iconStar, "加星标").OnClick(do(verbStar))
		}
		if can(verbSnooze) {
			rowButton(c, "snooze", iconClock, "稍后处理").Menu(func(m *ui.Menu) { a.snoozeMenu(m, threads, run) })
		}
	})
}

// rowButton is a small icon button over a row of the list.
func rowButton(c *ui.Context, key string, icon *ui.SVG, label string) ui.Element {
	t := c.Theme()
	b := kit.Button(c.Key(key), "").Label(label).Tooltip(label).Padding(4).Background(ui.Transparent).Border(0, ui.Transparent)
	if b.Hovered() {
		b.Background(t.Text.Alpha(.08))
	}
	return b.Children(func() { ui.Icon(c, icon).Size(16, 16).TextColor(t.TextMuted) })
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
	return r != nil && (r.status.State == backend.Syncing || r.status.State == backend.Connecting)
}
