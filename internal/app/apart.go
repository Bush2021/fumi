package app

import (
	"slices"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// threadWin is a thread open in a window of its own, with a reader and
// web views of the window's.
type threadWin struct {
	r       *reader
	web     webPool
	win     *mygo.Window
	c       *ui.Context
	account string
	// unread is set until the window shows its thread and starts the
	// wait to mark it read.
	unread bool
}

// rd is the reader of the window whose view or handler runs: that of a
// thread open apart, else the main window's.
func (a *App) rd() *reader {
	if len(a.apart) > 0 {
		c := ui.Current()
		for _, tw := range a.apart {
			if tw.c != nil && tw.c == c {
				return tw.r
			}
		}
	}
	return &a.reader
}

// poolOf returns the web views of the window a reader is in.
func (a *App) poolOf(r *reader) (*webPool, *mygo.Window) {
	for _, tw := range a.apart {
		if tw.r == r {
			return &tw.web, tw.win
		}
	}
	return &a.web, a.win
}

// openApart opens a thread of the list in a window of its own, as Outlook
// and Apple Mail do on a double click, and marks it read.
func (a *App) openApart(thread int64) {
	for _, tw := range a.apart {
		if tw.r.thread.Peek() == thread && tw.win != nil {
			tw.win.Focus()
			return
		}
	}
	account, mailbox := a.scopeOf(thread)
	tw := a.newApart(account, thread, mailbox)
	title := subject(a.list.rowOf(thread).Subject)
	tw.win = mygo.NewWindow(kitWindow(mygo.WindowOptions{
		Title: title, Width: 820, Height: 760, MinWidth: 480, MinHeight: 360,
		Content: ui.View(func() {
			kit.Apply()
			a.apartView(tw)
		}),
	}))
	tw.win.OnClosed(func() {
		tw.web.closed = true
		tw.r.stopReading()
		tw.win = nil
		a.apart = slices.DeleteFunc(a.apart, func(x *threadWin) bool { return x == tw })
	})
	tw.unread = true
	tw.win.Show()
}

// newApart makes the reader of a thread open apart, and loads it.
func (a *App) newApart(account string, thread, mailbox int64) *threadWin {
	tw := &threadWin{r: &reader{}, account: account}
	tw.r.init()
	tw.r.thread.Set(thread)
	tw.r.mailbox = mailbox
	a.apart = append(a.apart, tw)
	a.loadApart(tw)
	return tw
}

// loadApart shows the thread of a window apart as the cache has it now.
func (a *App) loadApart(tw *threadWin) {
	r := tw.r
	thread, mailbox := r.thread.Peek(), r.mailbox
	go func() {
		msgs, bodies := a.loadThread(thread, mailbox)
		a.post(func() {
			if r.thread.Peek() != thread {
				return
			}
			if len(msgs) == 0 && r.loaded.Peek() {
				// Gone, as deleted or archived elsewhere.
				if tw.win != nil {
					tw.win.Close()
				}
				return
			}
			first := !r.loaded.Peek()
			r.set(msgs, bodies)
			// The latest message opens, not the draft of a reply below it.
			if shown := a.shownMessages(r); first && len(shown) > 0 {
				r.open.Add(shown[len(shown)-1].ID)
			}
		})
	}()
}

// apartView is the view of a window showing a thread: its messages, with
// what answers them, and the reader's keys.
func (a *App) apartView(tw *threadWin) {
	tw.c = ui.Current()
	r := tw.r
	if tw.unread {
		tw.unread = false
		c := tw.c
		c.Post(func() { a.readOpened(r, c, tw.account, r.thread.Peek(), r.mailbox) })
	}
	r.hit = ui.NewMemo(func() findHit { return a.findHit(r) })
	a.readerKeys()
	a.findOpens()
	a.blockDialog()
	a.unsubscribeDialog()
	ui.Shortcut(0, ui.KeyEscape, func() {
		if tw.win != nil && !r.finding.Peek() {
			tw.win.Close()
		}
	})
	shown := ui.NewMemoFunc(func() []store.Message { return a.shownMessages(r) }, func(x, y []store.Message) bool {
		return slices.EqualFunc(x, y, func(p, q store.Message) bool { return p.ID == q.ID })
	})
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Key("toolbar").Style(kit.TopPadding(kit.PageSide, 4, kit.PageSide-8)).DragWindow().Children(func() {
			ui.Row().Style(s.MinHeight(40), s.Align(s.Center), s.Grow(1), s.Gap(2)).Children(func() {
				for _, b := range []struct {
					key, label string
					icon       *ui.SVG
					kind       replyKind
				}{{"reply", locales.Reply(), iconReply, replyOne}, {"reply-all", locales.ReplyAll(), iconReplyAll, replyAll}, {"forward", locales.Forward(), iconForward, forward}} {
					kit.IconButton(b.key, b.icon, b.label, "").OnClick(func() { a.reply(b.kind) })
				}
				ui.Spacer()
				a.zoomButton()
			})
		})
		r.bar = ui.FindBar(r.finding, r.query, func() int { return a.findCount(r) }, r.current)
		ui.Show(r.loaded.Get, func() {
			ui.ScrollView().Style(s.Grow(1), s.Padding(4, kit.PageSide, kit.PageSide)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(func() string {
						if msgs := r.msgs.Get(); len(msgs) > 0 {
							return subject(msgs[0].Subject)
						}
						return ""
					}).Style(s.FontSize(20), s.FontWeight(600), s.Width(s.Fill), s.Margin(0, 0, 12, 0)).Selectable()
					a.mutedBar()
					ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(func() {
						ui.For(shown, func(m store.Message) int64 { return m.ID }, a.messageView)
						a.sending(r)
					})
				})
			})
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() { ui.Spinner().Label(locales.Loading()) })
		})
	})
}
