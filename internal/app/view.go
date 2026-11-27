package app

import (
	"slices"
	"strconv"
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
			n := 0
			for _, acc := range a.accounts.List {
				for _, b := range a.boxes[acc.ID] {
					if b.Role == store.RoleInbox {
						n += b.Unread
					}
				}
			}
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
					item := kit.NavItem(c.Key(id), id, icon, mailboxName(b), a.nav == id, badge)
					item.ContextMenu(func(m *ui.Menu) { a.mailboxMenu(m, b, &menuRun) })
					a.dropTarget(c, item, b)
					if b.Role == "" && b.Depth() > 0 {
						item.PaddingStart(float32(12 * b.Depth()))
					}
				}
			})
		}
		if len(a.outgoing) > 0 {
			n := strconv.Itoa(len(a.outgoing))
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
		if kit.IconButton(c, "settings", iconSettings, "设置", "").Clicked() {
			a.nav = navSettings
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
			ui.Row(c).Padding(kit.Top(c), kit.PageSide, 0).Children(func() { kit.Title(c, "Fumi") })
			kit.Empty(c, iconMail, "还没有邮箱账户", "", func() {
				if ui.PrimaryButton(c, "添加账户").Clicked() {
					a.form.start()
				}
			})
		})
	default:
		if ui.Split(c, &a.settings.ListWidth, func() { a.listPane(c) }, func() { a.readerPane(c) }).Fill().Changed() {
			a.settings.ListWidth = max(a.settings.ListWidth, 280)
		}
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
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).Padding(kit.Top(c), 12, 8, kit.PageSide).Gap(8).AlignItems(ui.Center).Children(func() {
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
				ui.CheckboxState(c.Key("check-all"), &all, "").Label("全选").Tooltip("全选").OnClick(func() { l.checkAll(all == ui.CheckOn) })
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
			search := ui.SearchField(c.Key("search"), &a.typed).Placeholder("搜索邮件").Label("搜索邮件").Grow(1).Bind(&a.searchField)
			if search.Changed() {
				a.typedAt = time.Now()
				c.After(searchDelay)
			}
		})
		if l.inbox && l.query == "" && !a.settings.OneInbox {
			a.tabBar(c)
		}
		if a.typed != l.query && time.Since(a.typedAt) >= searchDelay {
			src := l.source()
			src.query, src.server = a.typed, false
			l.show(src)
			a.reload()
		}
		a.threadRows(c, hasBox, b)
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
		fg, muted, dot := t.Text, t.TextMuted, t.Accent
		weight := 400
		if r.Unread {
			weight = 600
		}
		line := ui.Row(rc).Padding(10, 12).Gap(8).AlignItems(ui.Start).Radius(t.Radius)
		line.ContextMenu(func(m *ui.Menu) { a.rowMenu(m, &menuRun) })
		line.Children(func() {
			if l.unified {
				if acc, ok := a.account(l.owners[id].account); ok && acc.Color != "" {
					ui.Box(rc).Absolute().Left(2).Top(12).Bottom(12).Width(3).Radius(2).Background(ui.Hex(acc.Color))
				}
			}
			on := l.checked() && l.picks.Has(id)
			ui.Checkbox(rc.Key("check"), &on, "").Label("选择 " + subjectOf(r)).Shrink(0).OnClick(func() { l.check(id, on) })
			mark := ui.Box(rc).Size(8, 8).Radius(4).Margin(6, 0, 0, 0).Shrink(0)
			if r.Unread {
				mark.Background(dot)
			}
			ui.Column(rc).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(rc).Gap(6).AlignItems(ui.Baseline).Children(func() {
					ui.Text(rc, senders(r.Senders)).SingleLine().MinWidth(0).FontWeight(weight).TextColor(fg)
					if r.Count > 1 {
						kit.Figure(ui.Text(rc, strconv.Itoa(r.Count)).FontSize(12).TextColor(muted)).Shrink(0)
					}
					ui.Spacer(rc)
					kit.Figure(ui.Text(rc, shortDate(r.Date, now)).FontSize(12).TextColor(muted)).Shrink(0)
				})
				ui.Row(rc).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(rc, subjectOf(r)).SingleLine().Grow(1).MinWidth(0).FontWeight(weight).TextColor(fg)
					if r.Attachments {
						ui.Icon(rc, iconPaperclip).Size(13, 13).TextColor(muted).Label("有附件")
					}
					if r.Flagged {
						ui.Icon(rc, iconStar).Size(13, 13).TextColor(fg).Label("已加星标")
					}
				})
				ui.Text(rc, r.Snippet+" ").FontSize(12).TextColor(muted).SingleLine()
			})
		})
	})
	c.SetTheme(t)
	l.clicked()
	if l.query != "" {
		a.serverSearchRow(c)
	}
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
