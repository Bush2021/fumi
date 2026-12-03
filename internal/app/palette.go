package app

import (
	"strconv"
	"strings"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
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
	if b.Role != "" || b.Delim == "" || isSnooze(b) && b.Depth() == 0 {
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
	out = append(out, command{label: locales.Compose(), words: "compose new write xie", key: "C", icon: iconPen, run: a.compose})
	if len(a.reader.msgs) > 0 && !a.list.checked() {
		for _, r := range []struct {
			label, words, key string
			icon              *ui.SVG
			kind              replyKind
		}{{locales.Reply(), "reply huifu", "R", iconReply, replyOne}, {locales.ReplyAll(), "reply all huifu", "A", iconReplyAll, replyAll}, {locales.Forward(), "forward zhuanfa", "F", iconForward, forward}} {
			out = append(out, command{label: r.label, words: r.words, key: r.key, icon: r.icon, run: func() { a.reply(r.kind) }})
		}
	}
	if len(threads) > 0 {
		add := func(v verb, label, words, key string, icon *ui.SVG) {
			if a.can(v) {
				out = append(out, command{label: label, words: words, key: key, icon: icon, run: func() { a.act(v, threads, 0) }})
			}
		}
		add(verbArchive, locales.Archive(), "archive guidang", "E", iconArchive)
		add(verbDelete, locales.Delete(), "delete trash shanchu", "#", iconTrash)
		add(verbJunk, locales.ReportSpam(), "junk spam report laji", "!", iconJunk)
		add(verbNotJunk, locales.NotSpam(), "not junk spam laji", "!", iconInbox)
		add(verbRead, locales.MarkRead(), "mark read yidu", "Shift+I", iconMailOpen)
		add(verbUnread, locales.MarkUnread(), "mark unread weidu", "Shift+U", iconMail)
		add(verbStar, locales.PaletteToggleStar(), "star unstar flag xingbiao", "S", iconStar)
		if a.can(verbMove) {
			out = append(out, command{label: locales.PaletteMoveTo(), words: "move yidong", key: "V", icon: iconFolderInput,
				run: func() { a.openPalette(true) }})
		}
		if !a.settings.OneInbox && a.list.inbox && a.list.query == "" && len(a.senders(threads)) > 0 {
			for _, t := range tabs {
				if t.cat != a.list.tab {
					cat := t.cat
					out = append(out, command{label: locales.PaletteMoveToTab(t.label()), words: "category tab guilei " + t.words, icon: iconInbox,
						run: func() { a.recategorize(threads, cat) }})
				}
			}
		}
	}
	if len(a.list.threads) > 0 && a.list.loaded {
		out = append(out, command{label: locales.ViewMarkAllRead(), words: "mark all read quanbu yidu", icon: iconCheckAll, run: a.markAllRead})
	}
	if len(a.undo.parts) > 0 {
		u := a.undo
		out = append(out, command{label: locales.Undo(), words: "undo chexiao", key: "Z", icon: iconUndo, run: func() { a.takeBack(u) }})
	}
	if account := a.list.account; account != "" {
		out = append(out, command{label: locales.PaletteNewFolder(), words: "new folder label xinjian wenjianjia biaoqian", icon: iconFolderPlus,
			run: func() { a.newFolder(account, 0) }})
	}
	out = append(out, command{label: locales.ViewSearchMail(), words: "search find sousuo", key: "/", icon: iconSearch,
		run: func() { a.searchField.Focus() }})
	for _, acc := range a.accounts.List {
		for _, b := range sorted(a.boxes[acc.ID]) {
			if b.NoSelect {
				continue
			}
			label := locales.PaletteGoTo(boxPath(b))
			if len(a.accounts.List) > 1 {
				label += " · " + acc.Label()
			}
			nav := "m" + strconv.FormatInt(b.ID, 10)
			out = append(out, command{label: label, words: "go " + b.Name, icon: boxIcon(b), run: func() { a.choose(nav) }})
		}
		if e := a.engine(acc.ID); e != nil {
			label := locales.PaletteSyncNow()
			if len(a.accounts.List) > 1 {
				label += " · " + acc.Label()
			}
			out = append(out, command{label: label, words: "sync refresh tongbu", icon: iconRefresh, run: e.Wake})
		}
	}
	out = append(out,
		command{label: locales.ViewSettings(), words: "settings shezhi", icon: iconSettings, run: a.openSettings},
		command{label: locales.ViewAddAccount(), words: "add account tianjia", icon: iconMail, run: func() { a.form.start() }},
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
			placeholder, label := locales.PalettePlaceholder(), locales.PaletteCommand()
			if p.move {
				placeholder, label = locales.PaletteMovePlaceholder(), locales.MoveTo()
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
				kit.Muted(c, locales.PaletteNoMatch()).Padding(12)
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
