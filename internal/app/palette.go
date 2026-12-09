package app

import (
	"strconv"
	"strings"

	kit "github.com/Bush2021/mygo-kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// palette is Ctrl+K's list of what the app can do, and V's of where the
// threads picked can go.
type palette struct {
	open   *ui.Signal[bool]
	move   *ui.Signal[bool] // it lists the mailboxes to move to
	query  *ui.Signal[string]
	chosen *ui.Signal[int]
}

func (p *palette) init() {
	if p.open == nil {
		p.open, p.move = ui.NewSignal(false), ui.NewSignal(false)
		p.query, p.chosen = ui.NewSignal(""), ui.NewSignal(0)
	}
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
	p := &a.palette
	p.init()
	p.move.Set(move)
	p.query.Set("")
	p.chosen.Set(0)
	p.open.Set(true)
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

// commands are what the palette lists, as things are as it opens.
func (a *App) commands(move bool) []command {
	var out []command
	account, mailbox, _ := a.pickedScope()
	threads := a.picked()
	boxes := a.boxes.Peek()
	if move {
		for _, b := range sorted(boxes[account]) {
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
	if len(a.reader.msgs.Peek()) > 0 && !a.list.checked() {
		for _, r := range []struct {
			label, words, key string
			icon              *ui.SVG
			kind              replyKind
		}{{locales.Reply(), "reply huifu", "R", iconReply, replyOne}, {locales.ReplyAll(), "reply all huifu", "A", iconReplyAll, replyAll}, {locales.Forward(), "forward zhuanfa", "F", iconForward, forward}} {
			out = append(out, command{label: r.label, words: r.words, key: r.key, icon: r.icon, run: func() { a.reply(r.kind) }})
		}
		rd := &a.reader
		if id := a.list.chosen.Peek(); id != 0 {
			out = append(out, command{label: locales.ViewOpenApart(), words: "open new window xin chuangkou", key: "Enter", icon: iconPopOut,
				run: func() { a.openApart(id) }})
		}
		out = append(out,
			command{label: locales.ReaderFind(), words: "find search chazhao", key: cmdKey("F"), icon: iconSearch, run: func() { rd.finding.Set(true) }},
			command{label: locales.ReaderZoomIn(), words: "zoom in bigger larger fangda", key: cmdKey("+"), icon: iconZoomIn, run: func() { a.zoomBy(1) }},
			command{label: locales.ReaderZoomOut(), words: "zoom out smaller suoxiao", key: cmdKey("-"), icon: iconZoomOut, run: func() { a.zoomBy(-1) }})
		if rd.zoom.Peek() != 1 {
			out = append(out, command{label: locales.ReaderZoomReset(), words: "zoom reset actual size huifu", key: cmdKey("0"), icon: iconZoomIn,
				run: func() { rd.zoom.Set(1) }})
		}
	}
	src := a.list.src.Peek()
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
		add(verbUnsnooze, locales.Unsnooze(), "unsnooze snooze shaohou", "", iconInbox)
		add(verbRead, locales.MarkRead(), "mark read yidu", "Shift+I", iconMailOpen)
		add(verbUnread, locales.MarkUnread(), "mark unread weidu", "Shift+U", iconMail)
		add(verbStar, locales.PaletteToggleStar(), "star unstar flag xingbiao", "S", iconStar)
		add(verbMute, locales.Mute(), "mute jingyin", "M", iconBellOff)
		if a.can(verbMove) {
			out = append(out, command{label: locales.PaletteMoveTo(), words: "move yidong", key: "V", icon: iconFolderInput,
				run: func() { a.openPalette(true) }})
		}
		if !a.settings.OneInbox && src.inbox && src.query == "" && len(a.senders(threads)) > 0 {
			for _, t := range tabs {
				if t.cat != src.tab {
					cat := t.cat
					out = append(out, command{label: locales.PaletteMoveToTab(t.label()), words: "category tab guilei " + t.words, icon: iconInbox,
						run: func() { a.recategorize(threads, cat) }})
				}
			}
		}
	}
	if len(a.list.threads.Peek()) > 0 && a.list.loaded.Peek() {
		out = append(out, command{label: locales.ViewMarkAllRead(), words: "mark all read quanbu yidu", icon: iconCheckAll, run: a.markAllRead})
	}
	if len(a.undo.parts) > 0 {
		u := a.undo
		out = append(out, command{label: locales.Undo(), words: "undo chexiao", key: "Z", icon: iconUndo, run: func() { a.takeBack(u) }})
	}
	if account := src.account; account != "" {
		out = append(out, command{label: locales.PaletteNewFolder(), words: "new folder label xinjian wenjianjia biaoqian", icon: iconFolderPlus,
			run: func() { a.newFolder(account, 0) }})
	}
	out = append(out, command{label: locales.ViewSearchMail(), words: "search find sousuo", key: "/", icon: iconSearch,
		run: func() { a.searchField.Focus() }})
	if len(a.accounts.List) > 1 {
		for _, role := range a.unifiedShown() {
			icon := roleIcons[role]
			if role == roleSnoozed {
				icon = iconClock
			}
			out = append(out, command{label: locales.PaletteGoTo(roleName(role)) + " · " + locales.ViewAllAccounts(), words: "go all " + role,
				icon: icon, run: func() { a.choose(navAll + role) }})
		}
	}
	for _, acc := range a.accounts.List {
		for _, b := range sorted(boxes[acc.ID]) {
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

var (
	paletteRow = s.Of(s.Height(38), s.Padding(0, 10), s.Gap(10), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.Text.Alpha(.06))))
	paletteChosen = s.Of(s.Background(s.Palette.Accent.Alpha(.14)), s.Hover(s.Background(s.Palette.Accent.Alpha(.14))))
	paletteIcon   = s.Of(s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted))
)

func (a *App) paletteView() {
	c := ui.Current()
	p := &a.palette
	p.init()
	radius := ui.Untrack(func() float32 { return c.Theme().Radius })
	ui.Dialog(p.open, func(ui.Element) {
		// V in the palette lists the mailboxes in it, anew.
		ui.DynamicOn(p.move.Get, func(move bool) {
			all := ui.Untrack(func() []command { return a.commands(move) })
			cmds := ui.NewMemoFunc(func() []command { return matching(all, p.query.Get()) }, nil)
			at := func() int { return min(max(p.chosen.Get(), 0), len(cmds.Get())-1) }
			var list *ui.ListElement[command, string]
			run := func(cmd command) {
				p.open.Set(false)
				cmd.run()
			}
			runChosen := func() {
				if i := ui.Untrack(at); i >= 0 {
					run(cmds.Peek()[i])
				}
			}
			move1 := func(d int) {
				n := len(cmds.Peek())
				i := min(max(ui.Untrack(at)+d, 0), n-1)
				p.chosen.Set(i)
				if list != nil && i >= 0 {
					list.ScrollTo(i, 0)
				}
			}
			ui.Shortcut(0, ui.KeyDown, func() { move1(1) })
			ui.Shortcut(0, ui.KeyUp, func() { move1(-1) })
			ui.Shortcut(0, ui.KeyEnter, runChosen)
			ui.Column().Style(s.Width(520), s.Gap(8)).Children(func() {
				placeholder, label := locales.PalettePlaceholder(), locales.PaletteCommand()
				if move {
					placeholder, label = locales.PaletteMovePlaceholder(), locales.MoveTo()
				}
				ui.TextInput(p.query).Placeholder(placeholder).OnSubmit(runChosen).OnTextKey(func(k ui.TextKey) bool {
					switch {
					case k.Mods == 0 && k.Key == ui.KeyDown:
						move1(1)
					case k.Mods == 0 && k.Key == ui.KeyUp:
						move1(-1)
					default:
						return false
					}
					return true
				}).OnChange(func() { p.chosen.Set(0) }).Key("palette").AutoFocus().Label(label)
				ui.Show(func() bool { return len(cmds.Get()) == 0 }, func() {
					kit.Muted(locales.PaletteNoMatch()).Style(s.Padding(12))
				}, func() {
					// Room on the right for the scroll bar, clear of the keys.
					list = ui.List(cmds, func(cmd command) string { return cmd.label + "\x00" + cmd.words }, func(cmd command, row ui.ListRow) {
						chosen := func() bool { return row.Index() == at() }
						ui.Row().Style(paletteRow, s.Radius(radius), s.When(chosen, paletteChosen)).Children(func() {
							ui.Icon(cmd.icon).Style(paletteIcon)
							ui.Text(cmd.label).Style(s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							if cmd.key != "" {
								kit.Figure(kit.Muted(cmd.key).Style(s.FontSize(12))).Style(s.NoShrink(true))
							}
						}).OnClick(func() { run(cmd) })
					}).RowLabel(func(cmd command) string { return cmd.label }).
						Style(s.Height(func() float32 { return float32(min(len(cmds.Get()), 9)) * 38 }), s.Padding(0, 14, 0, 0))
					list.Key("commands")
				})
			})
		})
	})
}
