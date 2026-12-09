package app

import (
	"context"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/invite"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// reader is the thread open beside the list.
type reader struct {
	thread  *ui.Signal[int64]
	mailbox int64 // the mailbox it was opened from, 0 for a search
	loaded  *ui.Signal[bool]
	msgs    *ui.Signal[[]store.Message]
	bodies  *ui.Signal[map[int64]store.Body]
	open    *ui.Set[int64]               // the messages shown whole
	fetch   map[int64]bool               // bodies being fetched
	errs    *ui.Signal[map[int64]string] // why a body did not come
	remote  *ui.Set[int64]               // messages whose remote images the user asked for
	quotes  *ui.Set[int64]               // messages whose quotation the user asked for
	thumbs  *ui.Signal[map[string]thumb] // pictures attached, by message and part
	asked   map[string]bool              // pictures attached being fetched or fetched
	docs    map[docKey]mailmime.Document
	getting *ui.Set[string]          // attachments being fetched, by message and part
	invites map[int64]*invite.Invite // parsed, nil for what did not parse
	// drafting is set once the draft of a reply in the thread was asked
	// to open below it.
	drafting bool
	cursor   int               // the message N and P moved to, -1 before they do
	scrollTo *ui.Signal[int64] // the message to bring into view
}

// thumb is a picture attached, made small to show; src is nil while it
// is fetched, and for one that did not come.
type thumb struct {
	src  *ui.Bitmap
	w, h float32
	done bool
}

// thumbMax is how large a picture attached shows.
const thumbW, thumbH = 200, 140

type docKey struct {
	msg    int64
	dark   bool
	remote bool
	trim   bool
}

func (r *reader) init() {
	r.thread, r.loaded = ui.NewSignal[int64](0), ui.NewSignal(false)
	r.msgs = ui.NewSignalFunc([]store.Message(nil), nil)
	r.bodies = ui.NewSignalFunc(map[int64]store.Body{}, nil)
	r.errs = ui.NewSignalFunc(map[int64]string{}, nil)
	r.thumbs = ui.NewSignalFunc(map[string]thumb{}, nil)
	r.open, r.remote, r.quotes = ui.NewSet[int64](), ui.NewSet[int64](), ui.NewSet[int64]()
	r.getting = ui.NewSet[string]()
	r.scrollTo = ui.NewSignal[int64](0)
	r.clear()
}

// clear forgets what the reader holds of its thread, the signals the
// views follow kept.
func (r *reader) clear() {
	r.mailbox = 0
	r.loaded.Set(false)
	r.msgs.Set(nil)
	r.bodies.Set(map[int64]store.Body{})
	r.errs.Set(map[int64]string{})
	r.thumbs.Set(map[string]thumb{})
	r.open.Clear()
	r.remote.Clear()
	r.quotes.Clear()
	r.getting.Clear()
	r.scrollTo.Set(0)
	r.fetch, r.asked, r.docs = map[int64]bool{}, map[string]bool{}, map[docKey]mailmime.Document{}
	r.invites = map[int64]*invite.Invite{}
	r.drafting, r.cursor = false, -1
}

func (r *reader) close() {
	r.thread.Set(0)
	r.clear()
}

// closeThread closes the thread open, leaving its row chosen; O opens it
// again.
func (a *App) closeThread() {
	if cm := a.inline.Peek(); cm != nil && cm.thread == a.reader.thread.Peek() {
		a.keepDraft(cm)
	}
	a.reader.close()
}

// stepMessage opens the message after the one N and P last moved to, or
// before it, and brings it into view.
func (a *App) stepMessage(d int) {
	r := &a.reader
	msgs := r.msgs.Peek()
	if len(msgs) == 0 {
		return
	}
	if r.cursor < 0 {
		r.cursor = len(msgs) - 1
	}
	r.cursor = min(max(r.cursor+d, 0), len(msgs)-1)
	m := msgs[r.cursor]
	r.open.Add(m.ID)
	r.scrollTo.Set(m.ID)
}

// set shows a thread's messages as the cache has them now.
func (r *reader) set(msgs []store.Message, bodies map[int64]store.Body) {
	first := !r.loaded.Peek()
	r.msgs.Set(msgs)
	if len(bodies) > 0 {
		all := maps.Clone(r.bodies.Peek())
		for id, b := range bodies {
			all[id] = b
			delete(r.fetch, id)
		}
		r.bodies.Set(all)
	}
	if first {
		// The latest message, and those not read, open.
		for i, m := range msgs {
			if i == len(msgs)-1 || m.Flags&store.Seen == 0 {
				r.open.Add(m.ID)
			}
		}
	}
	r.loaded.Set(true)
}

func (a *App) loadThread(thread, mailbox int64) ([]store.Message, map[int64]store.Body) {
	msgs, err := a.store.ThreadMessages(thread, mailbox)
	if err != nil {
		log.Printf("thread: %v", err)
	}
	bodies := map[int64]store.Body{}
	for _, m := range msgs {
		if !m.HasBody {
			continue
		}
		if b, ok, err := a.store.Body(m.ID); err == nil && ok {
			bodies[m.ID] = b
		}
	}
	return msgs, bodies
}

// openThread shows a thread in the reader, and marks it read.
func (a *App) openThread(account string, thread, mailbox int64) {
	if cm := a.inline.Peek(); cm != nil && cm.thread != thread {
		// A reply left behind goes on as a draft.
		a.keepDraft(cm)
	}
	a.reader.close()
	a.reader.thread.Set(thread)
	a.reader.mailbox = mailbox
	go func() {
		msgs, bodies := a.loadThread(thread, mailbox)
		a.post(func() {
			r := &a.reader
			if r.thread.Peek() != thread {
				return
			}
			r.set(msgs, bodies)
			// The latest message opens, not the draft of a reply below it.
			if shown := ui.Untrack(a.shownMessages); len(shown) > 0 {
				r.open.Add(shown[len(shown)-1].ID)
			}
			a.readOpened(account, thread, mailbox)
			if p := a.replyNext; p.thread == thread {
				a.replyNext = pendingReply{}
				a.reply(p.kind)
			}
		})
	}()
}

// readOpened marks the thread just opened read, at once or once it has
// been open as long as the user chose; one left before then stays unread.
func (a *App) readOpened(account string, thread, mailbox int64) {
	a.stopReading()
	switch d := a.readDelay(); {
	case d < 0:
	case d == 0 || a.c == nil:
		a.readOpen(account, thread, mailbox)
	default:
		a.reading = a.c.After(d, func() {
			a.reading = nil
			if a.reader.thread.Peek() == thread {
				a.readOpen(account, thread, mailbox)
			}
		})
	}
}

func (a *App) stopReading() {
	if a.reading != nil {
		a.reading()
		a.reading = nil
	}
}

// readChoices are the waits Settings offers, in seconds.
var readChoices = []int{0, 2, 5, -1}

// readDelay is how long a thread is open before it is marked read, below
// zero for never.
func (a *App) readDelay() time.Duration {
	if a.settings.ReadAfter < 0 {
		return -1
	}
	return time.Duration(a.settings.ReadAfter) * time.Second
}

// readOpen marks the thread open read: in the reader at once, and in the
// cache through markRead, which the list tells later.
func (a *App) readOpen(account string, thread, mailbox int64) {
	a.stopReading()
	a.reader.msgs.Update(func(msgs []store.Message) []store.Message {
		msgs = slices.Clone(msgs)
		for i := range msgs {
			msgs[i].Flags |= store.Seen
		}
		return msgs
	})
	go a.markRead(account, thread, mailbox)
}

// readerShows is what the reader shows.
type readerShows int

const (
	readerNone readerShows = iota
	readerPicked
	readerLoading
	readerGone
	readerThread
)

// readerState decides what the reader pane is made of: the thread open
// is made anew for each thread.
type readerState struct {
	shows  readerShows
	picked int
	thread int64
}

func (a *App) readerState() readerState {
	r := &a.reader
	switch {
	case a.list.checked():
		return readerState{shows: readerPicked, picked: a.list.picks.Len()}
	case r.thread.Get() == 0:
		return readerState{shows: readerNone}
	case !r.loaded.Get():
		return readerState{shows: readerLoading}
	case len(r.msgs.Get()) == 0:
		return readerState{shows: readerGone}
	}
	return readerState{shows: readerThread, thread: r.thread.Get()}
}

func (a *App) readerPane() {
	ui.DynamicOn(a.readerState, func(st readerState) {
		switch st.shows {
		case readerPicked:
			a.pickedPane(st.picked)
		case readerNone:
			kit.Empty(iconMailOpen, locales.ReaderNoneOpen(), "", nil)
		case readerLoading:
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() { ui.Spinner().Label(locales.Loading()) })
		case readerGone:
			kit.Empty(iconMailOpen, locales.ReaderGone(), "", nil)
		default:
			a.threadPane(st.thread)
		}
	})
}

// draftState is what decides that the draft of a reply in the thread
// opens below it.
type draftState struct {
	draft   int64
	writing bool
}

// threadPane shows the thread open.
func (a *App) threadPane(thread int64) {
	r := &a.reader
	shown := ui.NewMemoFunc(a.shownMessages, func(x, y []store.Message) bool {
		return slices.EqualFunc(x, y, func(p, q store.Message) bool { return p.ID == q.ID })
	})
	ui.Watch(func() draftState {
		_, draft := a.threadView()
		st := draftState{writing: a.writing()}
		if draft != nil {
			st.draft = draft.ID
		}
		return st
	}, func(st, _ draftState) {
		if st.draft == 0 || st.writing || r.drafting {
			return
		}
		for _, m := range r.msgs.Peek() {
			if m.ID == st.draft {
				r.drafting = true
				a.editDraft(m, thread)
			}
		}
	})
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		a.toolbar(true)
		ui.ScrollView().Style(s.Grow(1), s.Padding(4, kit.PageSide, kit.PageSide)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.Text(func() string {
					if msgs := r.msgs.Get(); len(msgs) > 0 {
						return subject(msgs[0].Subject)
					}
					return ""
				}).Style(s.FontSize(20), s.FontWeight(600), s.Width(s.Fill), s.Margin(0, 0, 12, 0), kit.PageEnter).Selectable()
				a.mutedBar()
				ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(func() {
					ui.For(shown, func(m store.Message) int64 { return m.ID }, a.messageView)
					a.sending()
				})
				a.replyArea()
			})
		})
	})
}

// writing tells whether the reply below the thread open is being written.
func (a *App) writing() bool {
	cm := a.inline.Get()
	return cm != nil && cm.thread == a.reader.thread.Get()
}

// replyShows is what goes below a thread.
type replyShows int

const (
	replyButtons replyShows = iota
	replyWriting
	replyNone
)

// replyArea is what goes below a thread: the reply being written, or the
// buttons that start one.
func (a *App) replyArea() {
	ui.Column().Style(s.Width(s.Fill), s.Padding(12, 0, 0, 0)).Children(func() {
		ui.DynamicOn(func() replyShows {
			if a.writing() {
				return replyWriting
			}
			shown, draft := a.threadView()
			if draft != nil || len(shown) == 0 || a.isDraft(shown[len(shown)-1]) {
				return replyNone
			}
			return replyButtons
		}, func(shows replyShows) {
			switch shows {
			case replyWriting:
				ui.DynamicOn(a.inline.Get, func(cm *composer) {
					if cm != nil {
						a.composerView(cm)
					}
				})
			case replyButtons:
				a.replyButtons()
			}
		})
	})
}

func (a *App) replyButtons() {
	ui.Row().Style(s.Wrap(true), s.Gap(8)).Children(func() {
		for _, b := range []struct {
			key, label, tip string
			icon            *ui.SVG
			kind            replyKind
		}{{"reply", locales.Reply(), "R", iconReply, replyOne}, {"reply-all", locales.ReplyAll(), "A", iconReplyAll, replyAll}, {"forward", locales.Forward(), "F", iconForward, forward}} {
			kit.Button("").Key(b.key).Label(b.label).Tooltip(b.tip).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Icon(b.icon).Style(s.Width(16), s.Height(16))
					ui.Text(b.label)
				})
			}).OnClick(func() { a.reply(b.kind) })
		}
	})
}

// sent is a reply the outbox holds, as the thread shows it.
type sent struct {
	id, err string
	cm      *composer
}

// sentReplies are the replies to the thread open the outbox holds.
func (a *App) sentReplies() []sent {
	r := &a.reader
	thread, msgs := r.thread.Get(), r.msgs.Get()
	var out []sent
	for _, it := range a.outgoing.Get() {
		cm := a.unsent[it.ID]
		mine := cm != nil && cm.thread == thread ||
			it.Answers != 0 && slices.ContainsFunc(msgs, func(m store.Message) bool { return m.ID == it.Answers })
		// One sent later shows in the outbox alone.
		if !mine || it.Due.After(time.Now().Add(a.undoSend()+time.Second)) {
			continue
		}
		out = append(out, sent{it.ID, it.Err, cm})
	}
	return out
}

// sending shows below a thread the replies to it the outbox holds, until
// the server's copy comes, as Gmail shows a reply at once.
func (a *App) sending() {
	ui.For(a.sentReplies, func(it sent) sent { return it }, func(it sent) {
		ui.Row().Style(s.Width(s.Fill), s.Padding(12, 0), s.Gap(12), s.Align(s.Start)).Children(func() {
			ui.Avatar(locales.Me(), nil).Style(s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(6)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Baseline)).Children(func() {
					ui.Text(locales.Me()).Style(s.FontWeight(600))
					if it.err != "" {
						ui.Text(locales.ReaderSendFailed(it.err)).Style(s.TextColor(s.Palette.Danger), s.MinWidth(0)).Selectable()
					} else {
						kit.Muted(locales.ReaderSending())
					}
				})
				if cm := it.cm; cm != nil {
					ui.Text(func() string { return strings.TrimSpace(strings.TrimSuffix(cm.doc.Text().PlainText(), cm.sig)) }).Style(s.MaxLines(8)).Selectable()
				}
			})
		})
	})
}

// threadView returns the messages the reader shows of its thread, and the
// draft of a reply in it, which shows as the reply being written: a draft
// alone, or one open in a window, shows as a message.
func (a *App) threadView() ([]store.Message, *store.Message) {
	msgs := a.reader.msgs.Get()
	var sent []store.Message
	var draft *store.Message
	for i, m := range msgs {
		if a.isDraft(m) {
			draft = &msgs[i]
		} else {
			sent = append(sent, m)
		}
	}
	if len(sent) == 0 || draft == nil || slices.ContainsFunc(a.composers.Get(), func(cm *composer) bool { return cm.messageID == draft.MessageID }) {
		return msgs, nil
	}
	return sent, draft
}

// shownMessages are the messages the reader shows of its thread.
func (a *App) shownMessages() []store.Message {
	shown, _ := a.threadView()
	return shown
}

// people names a message's recipients, the account's own as "me".
func (a *App) people(list []store.Address) string {
	out := make([]string, len(list))
	for i, ad := range list {
		out[i] = ad.Label()
		if a.own(ad.Addr) {
			out[i] = locales.Me()
		}
	}
	return strings.Join(out, ", ")
}

// isDraft tells a message of a Drafts mailbox.
func (a *App) isDraft(m store.Message) bool {
	b, ok := a.mailbox("m" + strconv.FormatInt(m.Mailbox, 10))
	return ok && b.Role == store.RoleDrafts
}

// toolbar holds the actions on the threads picked, above the reader, and
// with steps, the buttons that open the thread above and below the one
// open.
func (a *App) toolbar(steps bool) {
	ui.Row().Key("toolbar").Style(kit.TopPadding(kit.PageSide, 4, kit.PageSide-8)).DragWindow().Children(func() {
		// As tall as a page's title, which the list's shares the line with.
		ui.Row().Style(s.MinHeight(40), s.Align(s.Center), s.Grow(1)).Children(func() {
			a.actionButtons()
			if steps {
				ui.Spacer()
				a.stepButtons()
			}
		})
	})
}

// stepButtons open the newer thread and the older, as K and J do.
func (a *App) stepButtons() {
	l := &a.list
	at := func() int { return slices.Index(l.threads.Get(), l.chosen.Get()) }
	ui.Row().Style(s.Gap(2), s.Align(s.Center)).Children(func() {
		kit.IconButton("newer", iconChevronUp, locales.ViewNewer(), locales.ActionsShortcut(locales.ViewNewer(), "K")).
			Disabled(func() bool { return at() <= 0 }).OnClick(func() { a.step(-1) })
		kit.IconButton("older", iconChevronDown, locales.ViewOlder(), locales.ActionsShortcut(locales.ViewOlder(), "J")).
			Disabled(func() bool { i := at(); return i < 0 || i >= len(l.threads.Get())-1 }).OnClick(func() { a.step(1) })
	})
}

// pickedPane shows, for several threads chosen, what can be done to them.
func (a *App) pickedPane(n int) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		a.toolbar(false)
		kit.Empty(iconMail, locales.ReaderSelected(n), "", nil)
	})
}

var (
	messageHead  = s.Of(s.Grow(1), s.MinWidth(0), s.Gap(12), s.Align(s.Start))
	attachedIcon = s.Of(s.Width(13), s.Height(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true), s.Margin(3, 0, 0, 0))
)

func (a *App) messageView(m store.Message) {
	r := &a.reader
	several := func() bool { return len(r.msgs.Get()) > 1 }
	open := func() bool { return r.open.Has(m.ID) || !several() }
	toggle := func() {
		if len(r.msgs.Peek()) > 1 {
			r.open.Toggle(m.ID)
		}
	}
	col := ui.Column().Style(s.Width(s.Fill), s.Padding(12, 0), s.Gap(12))
	ui.Watch(func() bool { return r.scrollTo.Get() == m.ID }, func(to, _ bool) {
		if to {
			r.scrollTo.Set(0)
			col.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Start})
		}
	})
	col.Children(func() {
		// The menu button is beside the header rather than in it: a header
		// that opens the message is one control, which hides what it holds.
		ui.Row().Style(s.Gap(4), s.Align(s.Start)).Children(func() {
			name := m.From.Label()
			if a.own(m.From.Addr) {
				name = locales.Me()
			}
			head := ui.Row().Style(messageHead, s.When(several, s.Cursor(s.CursorPointer))).Focusable().Label(name)
			head.Children(func() {
				ui.Avatar(name, nil).Style(s.NoShrink(true))
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Baseline)).Children(func() {
						ui.Text(name).Style(s.FontWeight(600), s.SingleLine(true), s.MinWidth(0), s.MaxWidth(320))
						ui.Show(func() bool { return a.isDraft(m) }, func() {
							ui.Text(locales.ReaderDraft()).Style(s.TextColor(s.Palette.Warning), s.NoShrink(true))
						})
						if name != m.From.Addr {
							kit.Muted(m.From.Addr).Style(s.SingleLine(true), s.MinWidth(0), s.Shrink(4))
						}
						a.unsubscribeButton(m)
					})
					ui.Show(open, func() {
						if line := a.toLine(m); line != "" {
							kit.Muted(line).Style(s.MaxLines(2))
						}
					}, func() {
						kit.Muted(m.Snippet + " ").Style(s.SingleLine(true))
					})
				})
				if len(m.Structure.Attachments) > 0 {
					ui.Show(func() bool { return !open() }, func() {
						ui.Icon(iconPaperclip).Style(attachedIcon).Label(locales.ReaderHasAttachments())
					})
				}
				kit.Figure(kit.Muted(readerDate(m.Date, time.Now()))).Style(s.NoShrink(true))
			})
			head.ContextMenu(func(menu *ui.Menu) { a.messageMenu(menu, m) })
			head.OnClick(toggle).OnShortcut(0, ui.KeyEnter, toggle)
			kit.IconButton("more", iconMore, locales.ReaderMore(), "").Style(s.Margin(-6, -6, -6, 0)).Menu(func(menu *ui.Menu) { a.messageMenu(menu, m) })
		})
		ui.Show(open, func() {
			ui.Column().Style(s.Width(s.Fill), s.PaddingStart(44), s.Gap(12)).Children(func() {
				a.inviteCard(m)
				a.body(m)
				a.attachments(m)
				ui.Show(func() bool { return a.isDraft(m) }, func() {
					ui.PrimaryButton(locales.ReaderEditDraft()).Key("edit-draft").Style(s.AlignSelf(s.Start)).OnClick(func() {
						a.editDraft(m, 0)
					})
				})
			})
		})
	})
}

// toLine says whom a message went to.
func (a *App) toLine(m store.Message) string {
	to, cc := m.Recipients.To, m.Recipients.Cc
	switch {
	case len(to) > 0 && len(cc) > 0:
		return locales.ReaderToCc(a.people(to), a.people(cc))
	case len(to) > 0:
		return locales.ReaderTo(a.people(to))
	case len(cc) > 0:
		return locales.ReaderCc(a.people(cc))
	}
	return ""
}

// bodyState is what the body of a message shows.
type bodyState struct {
	body store.Body
	ok   bool
	err  string
}

func (a *App) body(m store.Message) {
	r := &a.reader
	ui.DynamicOn(func() bodyState {
		b, ok := r.bodies.Get()[m.ID]
		return bodyState{b, ok, r.errs.Get()[m.ID]}
	}, func(st bodyState) {
		switch {
		case !st.ok && st.err != "":
			ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
				ui.Text(locales.ReaderBodyFailed(st.err)).Style(s.TextColor(s.Palette.Danger), s.Grow(1)).Selectable()
				kit.Button(locales.ReaderRetry()).OnClick(func() {
					r.errs.Update(func(errs map[int64]string) map[int64]string {
						errs = maps.Clone(errs)
						delete(errs, m.ID)
						return errs
					})
				})
			})
		case !st.ok:
			a.fetchBody(m)
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Spinner()
				kit.Muted(locales.ReaderLoadingBody())
			})
		case st.body.HTML != "":
			a.htmlBody(m, st.body)
		case strings.TrimSpace(st.body.Text) == "":
			kit.Muted(locales.ReaderNoBody())
		default:
			a.plainBody(m, st.body.Text)
		}
	})
}

var quoteLine = s.Of(s.BorderColor(s.Palette.Border), s.PaddingStart(12), s.TextColor(s.Palette.TextMuted), s.BorderWidth(0, 0, 0, 2))

// plainBody shows a message of plain text, its quotation hidden unless
// the user asked for it.
func (a *App) plainBody(m store.Message, plain string) {
	r := &a.reader
	flowed := m.Structure.Text != nil && m.Structure.Text.Flowed
	ui.DynamicOn(func() bool { return r.quotes.Has(m.ID) }, func(whole bool) {
		blocks, trimmed := mailmime.Blocks(plain, flowed), false
		if !whole {
			blocks, trimmed = mailmime.Trim(blocks)
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Selectable().Children(func() {
			for _, blk := range blocks {
				if blk.Depth == 0 {
					linkified(blk.Text)
					continue
				}
				ui.Column().Style(quoteLine, s.MarginStart(float32(12*(blk.Depth-1)))).Children(func() { linkified(blk.Text) })
			}
		})
		a.quoteButton(m, trimmed)
	})
}

var quoteButtonLook = s.Of(s.Padding(0, 6), s.Height(16), s.Radius(4), s.Background(s.Palette.Text.Alpha(.08)),
	s.BorderWidth(0), s.BorderColor(s.Transparent), s.AlignSelf(s.Start), s.Hover(s.Background(s.Palette.Text.Alpha(.14))))

// quoteButton shows or hides the quotation a message ends with, which
// repeats the messages before it.
func (a *App) quoteButton(m store.Message, trimmed bool) {
	r := &a.reader
	if !trimmed && !ui.Untrack(func() bool { return r.quotes.Has(m.ID) }) {
		return
	}
	label := func() string {
		if r.quotes.Has(m.ID) {
			return locales.ReaderHideQuote()
		}
		return locales.ReaderShowQuote()
	}
	kit.Button("").Key("quote").Label(label).Tooltip(label).Style(quoteButtonLook).Children(func() {
		ui.Icon(iconMore).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted))
	}).OnClick(func() { r.quotes.Toggle(m.ID) })
}

// links finds the addresses of web pages in plain text.
var links = regexp.MustCompile("https?://[^\\s<>\"'（）【】「」，。]+")

// linkified shows plain text with its web addresses as links.
func linkified(text string) {
	spans := links.FindAllStringIndex(text, -1)
	if len(spans) == 0 {
		ui.Text(text)
		return
	}
	ui.RichText(func() {
		at := 0
		for _, sp := range spans {
			url := strings.TrimRight(text[sp[0]:sp[1]], ".,;:!?)]")
			if sp[0] > at {
				ui.Text(text[at:sp[0]])
			}
			kit.Link(url, url)
			at = sp[0] + len(url)
		}
		if at < len(text) {
			ui.Text(text[at:])
		}
	})
}

// fetchBody asks the account's engine for a body the cache lacks; the
// cache's change brings it to the reader.
func (a *App) fetchBody(m store.Message) {
	r := &a.reader
	if r.fetch[m.ID] {
		return
	}
	e := a.engine(m.Account)
	if e == nil {
		return
	}
	r.fetch[m.ID] = true
	thread := r.thread.Peek()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		err := e.FetchBody(ctx, m)
		if err == nil {
			return
		}
		a.post(func() {
			if r.thread.Peek() == thread {
				delete(r.fetch, m.ID)
				r.errs.Update(func(errs map[int64]string) map[int64]string {
					errs = maps.Clone(errs)
					errs[m.ID] = errorText(err)
					return errs
				})
			}
		})
	}()
}

// mailTheme is how an HTML message looks in the theme. It takes the
// theme's own colors: a color of s.Palette is only a name, which a web
// page can't read.
func mailTheme(t *ui.Theme) mailmime.Theme {
	link := t.Accent
	if t.Dark {
		link = t.Accent.Mix(s.Hex("#ffffff"), .45)
	}
	return mailmime.Theme{Text: css(t.Text), Link: css(link), Quote: css(t.TextMuted.Alpha(.4)), Page: css(t.Background), Dark: t.Dark}
}

// htmlState is what an HTML message is prepared for.
type htmlState struct {
	dark, remote, trim bool
}

func (a *App) htmlBody(m store.Message, b store.Body) {
	c := ui.Current()
	r := &a.reader
	radius := ui.Untrack(func() float32 { return c.Theme().Radius })
	ui.DynamicOn(func() htmlState {
		return htmlState{c.Theme().Dark, a.showsRemote(m), !r.quotes.Has(m.ID)}
	}, func(st htmlState) {
		key := docKey{m.ID, st.dark, st.remote, st.trim}
		doc, ok := r.docs[key]
		if !ok {
			doc = mailmime.Prepare(b.HTML, mailmime.Options{
				CIDBase: "cid/",
				Remote:  st.remote,
				Trim:    st.trim,
				Theme:   mailTheme(ui.Untrack(c.Theme)),
			})
			r.docs[key] = doc
		}
		if doc.Remote > 0 && !st.remote {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(8, 12), s.Radius(radius), s.Background(s.Palette.Surface)).Children(func() {
				ui.Icon(iconImage).Style(s.TextColor(s.Palette.TextMuted))
				kit.Muted(locales.ReaderRemoteHidden()).Style(s.Grow(1))
				kit.Button(locales.ReaderShowImages()).OnClick(func() { r.remote.Add(m.ID) })
				if m.From.Addr != "" {
					kit.Button(locales.ReaderAlwaysShowImages()).OnClick(func() {
						a.settings.RemoteFrom = append(a.settings.RemoteFrom, m.From.Addr)
						a.saveSettings()
					})
				}
			})
		}
		a.webBody(m.ID, doc.HTML)
		a.quoteButton(m, doc.Trimmed)
	})
}

// webBody shows a message's HTML in a web view of the pool, once one is
// free.
func (a *App) webBody(msg int64, html string) {
	base := fmt.Sprintf("fumi://localhost/m%d/", msg)
	var first *webSlot
	var slot *ui.Signal[*webSlot]
	release := a.web.take(msg, func(w *webSlot) {
		w.show(html, base)
		if slot == nil {
			first = w
		} else {
			slot.Set(w)
		}
	})
	ui.OnCleanup(release)
	slot = ui.NewSignal(first)
	if first == nil {
		a.makeWebView()
	}
	ui.DynamicOn(slot.Get, func(w *webSlot) {
		if w == nil {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Spinner()
				kit.Muted(locales.ReaderPreparing())
			})
			return
		}
		ui.WebView(w.view).Style(s.AlignSelf(s.Stretch), s.Height(func() float32 { return max(w.height.Get(), 48) }))
	})
}

// showsRemote tells a message whose remote images load.
func (a *App) showsRemote(m store.Message) bool {
	st := a.shownSettings.Get()
	return !st.AskRemote || a.reader.remote.Has(m.ID) || slices.Contains(st.RemoteFrom, m.From.Addr)
}

func (a *App) attachments(m store.Message) {
	c := ui.Current()
	r := &a.reader
	if len(m.Structure.Attachments) == 0 {
		return
	}
	radius := ui.Untrack(func() float32 { return c.Theme().Radius })
	ui.Row().Style(s.Wrap(true), s.Gap(12), s.Align(s.End)).Children(func() {
		for i, p := range m.Structure.Attachments {
			name := p.Name
			if name == "" {
				name = locales.ReaderAttachmentNumber(i + 1)
			}
			key := fmt.Sprintf("%d/%v", m.ID, p.Path)
			getting := func() bool { return r.getting.Has(key) }
			a.fetchThumb(m, p, key)
			ui.Column().Key(key + "/card").Style(s.Gap(4)).Children(func() {
				// A picture shows small above its name, as Gmail's.
				ui.Show(func() bool { return r.thumbs.Get()[key].src != nil }, func() {
					th := r.thumbs.Peek()[key]
					kit.Button("").Key(key+"/thumb").Label(locales.ReaderOpenAttachment(name)).Tooltip(name).
						Style(s.Padding(0), s.Radius(radius), s.Overflow(s.ClipY)).Children(func() {
						ui.Image(th.src).Style(s.Width(th.w), s.Height(th.h))
					}).OnClick(func() { a.openAttachment(m, p, key, name) })
				})
				ui.Row().Style(s.Gap(2), s.Align(s.Center)).Children(func() {
					btn := kit.Button("").Key(key).Label(locales.ReaderOpenAttachment(name)).Tooltip(name).Disabled(getting)
					btn.Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Show(getting, func() { ui.Spinner() }, func() { ui.Icon(iconPaperclip) })
							ui.Text(name).Style(s.SingleLine(true), s.MaxWidth(220))
							kit.Muted(size(p.Size))
						})
					})
					btn.ContextMenu(func(menu *ui.Menu) {
						menu.Item(locales.ReaderOpen()).OnClick(func() {
							a.openAttachment(m, p, key, name)
						})
						menu.Item(locales.ReaderSaveAs()).OnClick(func() {
							a.saveAttachment(m, p, key, name)
						})
					})
					btn.OnClick(func() { a.openAttachment(m, p, key, name) })
					kit.IconButton(key+"/save", iconDownload, locales.ReaderSaveAttachmentAs(name), locales.ReaderSaveAs()).Disabled(getting).
						OnClick(func() { a.saveAttachment(m, p, key, name) })
				})
			})
		}
	})
}

// fetchThumb fetches the picture of an image attached, the first time it
// shows.
func (a *App) fetchThumb(m store.Message, p mailmime.Part, key string) {
	r := &a.reader
	if !strings.HasPrefix(p.Type, "image/") || p.Size > 10<<20 || r.asked[key] {
		return
	}
	e := a.engine(m.Account)
	if e == nil {
		return
	}
	r.asked[key] = true
	thread := r.thread.Peek()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		th := thumb{done: true}
		if data, err := e.FetchPart(ctx, m, p); err == nil {
			if src, err := ui.DecodeBitmapScaled(data, 2*thumbW); err == nil {
				bw, bh := src.Size()
				if bw > 0 && bh > 0 {
					scale := min(float32(thumbW)/float32(bw), float32(thumbH)/float32(bh), 1)
					th.src, th.w, th.h = src, float32(bw)*scale, float32(bh)*scale
				}
			}
		}
		a.post(func() {
			if r.thread.Peek() == thread {
				r.thumbs.Update(func(all map[string]thumb) map[string]thumb {
					all = maps.Clone(all)
					all[key] = th
					return all
				})
			}
		})
	}()
}

// openAttachment fetches an attachment into the cache and opens it with
// the app the system has for it.
func (a *App) openAttachment(m store.Message, p mailmime.Part, key, name string) {
	r := &a.reader
	e := a.engine(m.Account)
	if e == nil {
		return
	}
	r.getting.Add(key)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		data, err := e.FetchPart(ctx, m, p)
		path := ""
		if err == nil {
			dir := filepath.Join(a.cacheDir, "attachments", fmt.Sprint(m.ID))
			path = filepath.Join(dir, safeName(name))
			if err = os.MkdirAll(dir, 0o700); err == nil {
				err = os.WriteFile(path, data, 0o600)
			}
		}
		a.post(func() {
			r.getting.Delete(key)
			if err == nil {
				err = mygo.Shell.OpenPath(path)
			}
			if err != nil {
				a.fail(func() string { return locales.ReaderOpenFailed(errorText(err)) })
			}
		})
	}()
}

// saveAttachment asks where to keep an attachment, then fetches it there.
func (a *App) saveAttachment(m store.Message, p mailmime.Part, key, name string) {
	r := &a.reader
	e := a.engine(m.Account)
	if e == nil {
		return
	}
	parent := a.win
	go func() {
		path, err := a.askSavePath(mygo.SaveDialogOptions{Parent: parent, Title: locales.ReaderSaveAttachment(), DefaultPath: safeName(name)})
		if err != nil || path == "" {
			return
		}
		a.post(func() { r.getting.Add(key) })
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		data, err := e.FetchPart(ctx, m, p)
		if err == nil {
			err = os.WriteFile(path, data, 0o644)
		}
		a.post(func() {
			r.getting.Delete(key)
			if err != nil {
				a.fail(func() string { return locales.ReaderSaveFailed(errorText(err)) })
				return
			}
			a.toast(func() ui.Toast { return ui.Toast{Title: locales.ReaderSavedTo(path), Type: "success"} })
		})
	}()
}

// safeName is a file name from a message, without what would lead it out
// of its folder or that Windows refuses.
func safeName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune("<>:\"/\\|?*", r) {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		name = "attachment"
	}
	return name
}

// saveSettings saves the settings, and shows them as they are now.
func (a *App) saveSettings() {
	a.shownSettings.Notify()
	if err := a.settings.Save(); err != nil {
		log.Printf("settings: %v", err)
	}
}
