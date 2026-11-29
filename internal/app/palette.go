package app

import (
	"strconv"
	"strings"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

// palette is Ctrl+K's list of what the app can do, and V's of where the
// threads picked can go.
type palette struct {
	open   bool
	move   bool // it lists the mailboxes to move to
	query  string
	chosen int
	list   ui.ListState
}

// command is a line of the palette.
type command struct {
	label string
	words string // other words it is found by
	key   string // its shortcut, as shown
	icon  *ui.SVG
	run   func()
}

func (a *App) openPalette(move bool) {
	a.palette = palette{open: true, move: move}
}

// boxPath names a mailbox with its parents, for lists of every mailbox.
func boxPath(b store.Mailbox) string {
	if b.Role != "" || b.Delim == "" {
		return mailboxName(b)
	}
	return strings.ReplaceAll(b.Name, b.Delim, " / ")
}

func boxIcon(b store.Mailbox) *ui.SVG {
	if i := roleIcons[b.Role]; i != nil {
		return i
	}
	if isSnooze(b) {
		return iconClock
	}
	return iconFolder
}

func (a *App) commands() []command {
	var out []command
	account, mailbox, _ := a.pickedScope()
	threads := a.picked()
	if a.palette.move {
		for _, b := range sorted(a.boxes[account]) {
			if b.NoSelect || b.ID == mailbox {
				continue
			}
			dest := b.ID
			out = append(out, command{label: boxPath(b), words: b.Name, icon: boxIcon(b),
				run: func() { a.act(verbMove, threads, dest) }})
		}
		return out
	}
	out = append(out, command{label: "写邮件", words: "compose new write xie", key: "C", icon: iconPen, run: a.compose})
	if len(a.reader.msgs) > 0 && !a.list.checked() {
		for _, r := range []struct {
			label, words, key string
			icon              *ui.SVG
			kind              replyKind
		}{{"回复", "reply huifu", "R", iconReply, replyOne}, {"回复全部", "reply all huifu", "A", iconReplyAll, replyAll}, {"转发", "forward zhuanfa", "F", iconForward, forward}} {
			out = append(out, command{label: r.label, words: r.words, key: r.key, icon: r.icon, run: func() { a.reply(r.kind) }})
		}
	}
	if len(threads) > 0 {
		add := func(v verb, label, words, key string, icon *ui.SVG) {
			if a.can(v) {
				out = append(out, command{label: label, words: words, key: key, icon: icon, run: func() { a.act(v, threads, 0) }})
			}
		}
		add(verbArchive, "归档", "archive guidang", "E", iconArchive)
		add(verbDelete, "删除", "delete trash shanchu", "#", iconTrash)
		add(verbJunk, "标为垃圾邮件", "junk spam laji", "!", iconJunk)
		add(verbNotJunk, "不是垃圾邮件", "not junk spam laji", "!", iconInbox)
		add(verbRead, "标为已读", "read yidu", "Shift+I", iconMailOpen)
		add(verbUnread, "标为未读", "unread weidu", "Shift+U", iconMail)
		add(verbStar, "加星标或取消", "star flag xingbiao", "S", iconStar)
		if a.can(verbMove) {
			out = append(out, command{label: "移动到…", words: "move yidong", key: "V", icon: iconFolderInput,
				run: func() { a.openPalette(true) }})
		}
		if !a.settings.OneInbox && a.list.inbox && a.list.query == "" && len(a.senders(threads)) > 0 {
			for _, t := range tabs {
				if t.cat != a.list.tab {
					cat := t.cat
					out = append(out, command{label: "归类到" + t.label, words: "category guilei " + t.words, icon: iconInbox,
						run: func() { a.recategorize(threads, cat) }})
				}
			}
		}
	}
	if len(a.list.threads) > 0 && a.list.loaded {
		out = append(out, command{label: "全部标为已读", words: "mark all read quanbu yidu", icon: iconCheckAll, run: a.markAllRead})
	}
	if len(a.undo.parts) > 0 {
		u := a.undo
		out = append(out, command{label: "撤销", words: "undo chexiao", key: "Z", icon: iconUndo, run: func() { a.takeBack(u) }})
	}
	if account := a.list.account; account != "" {
		out = append(out, command{label: "新建文件夹", words: "new folder label xinjian wenjianjia biaoqian", icon: iconFolderPlus,
			run: func() { a.newFolder(account, 0) }})
	}
	out = append(out, command{label: "搜索邮件", words: "search find sousuo", key: "/", icon: iconSearch,
		run: func() { a.searchField.Focus() }})
	for _, acc := range a.accounts.List {
		for _, b := range sorted(a.boxes[acc.ID]) {
			if b.NoSelect {
				continue
			}
			label := "转到" + boxPath(b)
			if len(a.accounts.List) > 1 {
				label += " · " + acc.Label()
			}
			nav := "m" + strconv.FormatInt(b.ID, 10)
			out = append(out, command{label: label, words: "go " + b.Name, icon: boxIcon(b), run: func() { a.choose(nav) }})
		}
		if e := a.engine(acc.ID); e != nil {
			label := "立即同步"
			if len(a.accounts.List) > 1 {
				label += " · " + acc.Label()
			}
			out = append(out, command{label: label, words: "sync refresh tongbu", icon: iconRefresh, run: e.Wake})
		}
	}
	out = append(out,
		command{label: "设置", words: "settings shezhi", icon: iconSettings, run: a.openSettings},
		command{label: "添加账户", words: "add account tianjia", icon: iconMail, run: func() { a.form.start() }},
	)
	return out
}

// matching keeps the commands whose words have every word of query.
func matching(cmds []command, query string) []command {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return cmds
	}
	var out []command
	for _, cmd := range cmds {
		text := strings.ToLower(cmd.label + " " + cmd.words)
		ok := true
		for _, t := range terms {
			if !strings.Contains(text, t) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, cmd)
		}
	}
	return out
}

func (a *App) paletteView(c *ui.Context) {
	p := &a.palette
	if !p.open {
		return
	}
	t := c.Theme()
	var run func()
	ui.Modal(c, &p.open, func() {
		cmds := matching(a.commands(), p.query)
		ui.Column(c).Width(520).Gap(8).Children(func() {
			placeholder, label := "输入命令或邮箱名", "命令"
			if p.move {
				placeholder, label = "移动到哪个邮箱？", "移动到"
			}
			field := ui.TextInput(c.Key("palette"), &p.query).AutoFocus().Placeholder(placeholder).Label(label)
			if field.Changed() {
				p.chosen = 0
			}
			p.chosen = min(max(p.chosen, 0), len(cmds)-1)
			switch {
			case c.Shortcut(0, ui.KeyDown):
				p.chosen = min(p.chosen+1, len(cmds)-1)
				p.list.ScrollIntoView(p.chosen)
			case c.Shortcut(0, ui.KeyUp):
				p.chosen = max(p.chosen-1, 0)
				p.list.ScrollIntoView(p.chosen)
			case (field.Submitted() || c.Shortcut(0, ui.KeyEnter)) && p.chosen >= 0:
				run = cmds[p.chosen].run
			}
			if len(cmds) == 0 {
				kit.Muted(c, "没有这样的命令").Padding(12)
				return
			}
			p.list.Label = func(i int) string { return cmds[i].label }
			// Room on the right for the scroll bar, clear of the keys.
			ui.List(c.Key("commands"), &p.list, len(cmds)).Height(float32(min(len(cmds), 9))*38).Padding(0, 14, 0, 0).Rows(func(row ui.ListRow) {
				cmd := cmds[row.Index]
				rc := row.Context
				line := ui.Row(rc).Height(38).Padding(0, 10).Gap(10).AlignItems(ui.Center).Radius(t.Radius).Cursor(ui.CursorPointer)
				if row.Index == p.chosen {
					line.Background(t.Accent.Alpha(.14))
				} else if line.Hovered() {
					line.Background(t.Text.Alpha(.06))
				}
				line.Children(func() {
					ui.Icon(rc, cmd.icon).Size(16, 16).TextColor(t.TextMuted)
					ui.Text(rc, cmd.label).SingleLine().Grow(1).MinWidth(0)
					if cmd.key != "" {
						kit.Figure(kit.Muted(rc, cmd.key).FontSize(12)).Shrink(0)
					}
				})
				if line.Clicked() {
					run = cmd.run
				}
			})
		})
	})
	if run != nil {
		*p = palette{}
		run()
	}
}
