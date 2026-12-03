package app

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/invite"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// reader is the thread open beside the list.
type reader struct {
	thread  int64
	mailbox int64 // the mailbox it was opened from, 0 for a search
	loaded  bool
	msgs    []store.Message
	bodies  map[int64]store.Body
	open    map[int64]bool   // the messages shown whole
	fetch   map[int64]bool   // bodies being fetched
	errs    map[int64]string // why a body did not come
	remote  map[int64]bool   // messages whose remote images the user asked for
	quotes  map[int64]bool   // messages whose quotation the user asked for
	thumbs  map[string]thumb // pictures attached, by message and part
	docs    map[docKey]mailmime.Document
	getting map[string]bool          // attachments being fetched, by message and part
	invites map[int64]*invite.Invite // parsed, nil for what did not parse
	// drafting is set once the draft of a reply in the thread was asked
	// to open below it.
	drafting bool
	cursor   int   // the message N and P moved to, -1 before they do
	scrollTo int64 // the message to bring into view
}

// thumb is a picture attached, made small to show; src is nil while it
// is fetched, and for one that did not come.
type thumb struct {
	src  ui.ImageSource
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
	r.bodies, r.open, r.fetch, r.errs = map[int64]store.Body{}, map[int64]bool{}, map[int64]bool{}, map[int64]string{}
	r.remote, r.docs, r.getting = map[int64]bool{}, map[docKey]mailmime.Document{}, map[string]bool{}
	r.quotes, r.thumbs = map[int64]bool{}, map[string]thumb{}
	r.invites = map[int64]*invite.Invite{}
}

func (r *reader) close() {
	*r = reader{cursor: -1}
	r.init()
}

// closeThread closes the thread open, leaving its row chosen; O opens it
// again.
func (a *App) closeThread() {
	if cm := a.inline; cm != nil && cm.thread == a.reader.thread {
		a.keepDraft(cm)
	}
	a.reader.close()
}

// stepMessage opens the message after the one N and P last moved to, or
// before it, and brings it into view.
func (a *App) stepMessage(d int) {
	r := &a.reader
	if len(r.msgs) == 0 {
		return
	}
	if r.cursor < 0 {
		r.cursor = len(r.msgs) - 1
	}
	r.cursor = min(max(r.cursor+d, 0), len(r.msgs)-1)
	m := r.msgs[r.cursor]
	r.open[m.ID] = true
	r.scrollTo = m.ID
}

// set shows a thread's messages as the cache has them now.
func (r *reader) set(msgs []store.Message, bodies map[int64]store.Body) {
	first := !r.loaded
	r.msgs, r.loaded = msgs, true
	for id, b := range bodies {
		r.bodies[id] = b
		delete(r.fetch, id)
	}
	if first {
		// The latest message, and those not read, open.
		for i, m := range msgs {
			if i == len(msgs)-1 || m.Flags&store.Seen == 0 {
				r.open[m.ID] = true
			}
		}
	}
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
	if cm := a.inline; cm != nil && cm.thread != thread {
		// A reply left behind goes on as a draft.
		a.keepDraft(cm)
	}
	a.reader.close()
	a.reader.thread, a.reader.mailbox = thread, mailbox
	go func() {
		msgs, bodies := a.loadThread(thread, mailbox)
		a.update(func() {
			r := &a.reader
			if r.thread != thread {
				return
			}
			r.set(msgs, bodies)
			// The latest message opens, not the draft of a reply below it.
			if shown, _ := a.threadView(); len(shown) > 0 {
				r.open[shown[len(shown)-1].ID] = true
			}
			// markRead marks them read, which the cache tells later.
			for i := range r.msgs {
				r.msgs[i].Flags |= store.Seen
			}
			if p := a.replyNext; p.thread == thread {
				a.replyNext = pendingReply{}
				a.reply(p.kind)
			}
		})
		a.markRead(account, thread, mailbox)
	}()
}

func (a *App) readerPane(c *ui.Context) {
	r := &a.reader
	t := c.Theme()
	if a.list.checked() {
		a.pickedPane(c, a.list.picks.Len())
		return
	}
	if r.thread == 0 {
		kit.Empty(c, iconMailOpen, locales.ReaderNoneOpen(), "", nil)
		return
	}
	if !r.loaded {
		ui.Column(c).Fill().Center().Children(func() { ui.Spinner(c).Label(locales.Loading()) })
		return
	}
	if len(r.msgs) == 0 {
		kit.Empty(c, iconMailOpen, locales.ReaderGone(), "", nil)
		return
	}
	shown, draft := a.threadView()
	writing := a.inline != nil && a.inline.thread == r.thread
	if draft != nil && !writing && !r.drafting {
		r.drafting = true
		a.editDraft(*draft, r.thread)
	}
	ui.Column(c).Fill().Children(func() {
		a.toolbar(c)
		ui.Scroll(c.Key(r.thread)).Grow(1).Padding(4, kit.PageSide, kit.PageSide).Children(func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, subject(r.msgs[0].Subject)).FontSize(20).FontWeight(600).Selectable().FillWidth().Margin(0, 0, 12, 0).Transition(kit.PageEnter)
				ui.Column(c).FillWidth().Gap(1).Dividers(1, t.Border).Children(func() {
					for i, m := range shown {
						a.messageView(c, m, len(shown) == 1 || i == len(shown)-1)
					}
					a.sending(c)
				})
				a.replyArea(c, shown, draft != nil, writing)
			})
		})
	})
}

// replyArea is what goes below a thread: the reply being written, or the
// buttons that start one.
func (a *App) replyArea(c *ui.Context, shown []store.Message, draft, writing bool) {
	ui.Column(c).FillWidth().Padding(12, 0, 0, 0).Children(func() {
		if writing {
			a.composerView(c, a.inline)
			return
		}
		if draft || a.isDraft(shown[len(shown)-1]) {
			return
		}
		ui.Row(c).Wrap().Gap(8).Children(func() {
			for _, b := range []struct {
				key, label, tip string
				icon            *ui.SVG
				kind            replyKind
			}{{"reply", locales.Reply(), "R", iconReply, replyOne}, {"reply-all", locales.ReplyAll(), "A", iconReplyAll, replyAll}, {"forward", locales.Forward(), "F", iconForward, forward}} {
				btn := kit.Button(c.Key(b.key), "").Label(b.label).Tooltip(b.tip)
				btn.Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, b.icon).Size(16, 16)
						ui.Text(c, b.label)
					})
				})
				if btn.Clicked() {
					a.reply(b.kind)
				}
			}
		})
	})
}

// sending shows below a thread the replies to it the outbox holds, until
// the server's copy comes, as Gmail shows a reply at once.
func (a *App) sending(c *ui.Context) {
	r := &a.reader
	t := c.Theme()
	for _, it := range a.outgoing {
		cm := a.unsent[it.ID]
		mine := cm != nil && cm.thread == r.thread ||
			it.Answers != 0 && slices.ContainsFunc(r.msgs, func(m store.Message) bool { return m.ID == it.Answers })
		// One sent later shows in the outbox alone.
		if !mine || it.Due.After(time.Now().Add(a.undoSend()+time.Second)) {
			continue
		}
		ui.Row(c.Key("out/"+it.ID)).FillWidth().Padding(12, 0).Gap(12).AlignItems(ui.Start).Children(func() {
			ui.Avatar(c, locales.Me(), nil).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Baseline).Children(func() {
					ui.Text(c, locales.Me()).FontWeight(600)
					if it.Err != "" {
						ui.Text(c, locales.ReaderSendFailed(it.Err)).TextColor(t.Danger).Selectable().MinWidth(0)
					} else {
						kit.Muted(c, locales.ReaderSending())
					}
				})
				if cm != nil {
					ui.Text(c, strings.TrimSpace(strings.TrimSuffix(cm.doc.Text().PlainText(), cm.sig))).MaxLines(8).Selectable()
				}
			})
		})
	}
}

// threadView returns the messages the reader shows of its thread, and the
// draft of a reply in it, which shows as the reply being written: a draft
// alone, or one open in a window, shows as a message.
func (a *App) threadView() ([]store.Message, *store.Message) {
	r := &a.reader
	var sent []store.Message
	var draft *store.Message
	for i, m := range r.msgs {
		if a.isDraft(m) {
			draft = &r.msgs[i]
		} else {
			sent = append(sent, m)
		}
	}
	if len(sent) == 0 || draft == nil || slices.ContainsFunc(a.composers, func(cm *composer) bool { return cm.messageID == draft.MessageID }) {
		return r.msgs, nil
	}
	return sent, draft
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

// toolbar holds the actions on the threads picked, above the reader.
func (a *App) toolbar(c *ui.Context) {
	ui.Row(c.Key("toolbar")).Padding(kit.Top(c), kit.PageSide, 4, kit.PageSide-8).DragWindow().Children(func() {
		// As tall as a page's title, which the list's shares the line with.
		ui.Row(c).MinHeight(40).AlignItems(ui.Center).Children(func() { a.actionButtons(c) })
	})
}

// pickedPane shows, for several threads chosen, what can be done to them.
func (a *App) pickedPane(c *ui.Context, n int) {
	ui.Column(c).Fill().Children(func() {
		a.toolbar(c)
		kit.Empty(c, iconMail, locales.ReaderSelected(n), "", nil)
	})
}

func (a *App) messageView(c *ui.Context, m store.Message, last bool) {
	r := &a.reader
	t := c.Theme()
	open := r.open[m.ID] || len(r.msgs) == 1
	col := ui.Column(c.Key(m.ID)).FillWidth().Padding(12, 0).Gap(12)
	if r.scrollTo == m.ID {
		r.scrollTo = 0
		col.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
	}
	col.Children(func() {
		// The menu button is beside the header rather than in it: a header
		// that opens the message is one control, which hides what it holds.
		ui.Row(c).Gap(4).AlignItems(ui.Start).Children(func() {
			name := m.From.Label()
			if a.own(m.From.Addr) {
				name = locales.Me()
			}
			head := ui.Row(c).Grow(1).MinWidth(0).Gap(12).AlignItems(ui.Start)
			if len(r.msgs) > 1 {
				head.Cursor(ui.CursorPointer).Focusable().Label(name)
			}
			head.Children(func() {
				ui.Avatar(c, name, nil).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Baseline).Children(func() {
						ui.Text(c, name).FontWeight(600).SingleLine().MinWidth(0).MaxWidth(320)
						if a.isDraft(m) {
							ui.Text(c, locales.ReaderDraft()).TextColor(t.Warning).Shrink(0)
						}
						if name != m.From.Addr {
							kit.Muted(c, m.From.Addr).SingleLine().MinWidth(0).Shrink(4)
						}
						a.unsubscribeButton(c, m)
					})
					if open {
						to, cc := m.Recipients.To, m.Recipients.Cc
						var line string
						switch {
						case len(to) > 0 && len(cc) > 0:
							line = locales.ReaderToCc(a.people(to), a.people(cc))
						case len(to) > 0:
							line = locales.ReaderTo(a.people(to))
						case len(cc) > 0:
							line = locales.ReaderCc(a.people(cc))
						}
						if line != "" {
							kit.Muted(c, line).MaxLines(2)
						}
					} else {
						kit.Muted(c, m.Snippet+" ").SingleLine()
					}
				})
				if !open && len(m.Structure.Attachments) > 0 {
					ui.Icon(c, iconPaperclip).Size(13, 13).TextColor(t.TextMuted).Label(locales.ReaderHasAttachments()).Shrink(0).Margin(3, 0, 0, 0)
				}
				kit.Figure(kit.Muted(c, readerDate(m.Date, time.Now()))).Shrink(0)
			})
			head.ContextMenu(func(menu *ui.Menu) { a.messageMenu(menu, m) })
			if len(r.msgs) > 1 && (head.Clicked() || head.Shortcut(0, ui.KeyEnter)) {
				r.open[m.ID] = !r.open[m.ID]
			}
			kit.IconButton(c, "more", iconMore, locales.ReaderMore(), "").Margin(-6, -6, -6, 0).Menu(func(menu *ui.Menu) { a.messageMenu(menu, m) })
		})
		if open {
			ui.Column(c).FillWidth().PaddingStart(44).Gap(12).Children(func() {
				a.inviteCard(c, m)
				a.body(c, m)
				a.attachments(c, m)
				if b, ok := a.mailbox("m" + strconv.FormatInt(m.Mailbox, 10)); ok && b.Role == store.RoleDrafts {
					if ui.PrimaryButton(c.Key("edit-draft"), locales.ReaderEditDraft()).AlignSelf(ui.Start).Clicked() {
						a.editDraft(m, 0)
					}
				}
			})
		}
		_ = t
	})
}

func (a *App) body(c *ui.Context, m store.Message) {
	r := &a.reader
	t := c.Theme()
	b, ok := r.bodies[m.ID]
	if !ok {
		if msg := r.errs[m.ID]; msg != "" {
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.ReaderBodyFailed(msg)).TextColor(t.Danger).Selectable().Grow(1)
				if kit.Button(c, locales.ReaderRetry()).Clicked() {
					delete(r.errs, m.ID)
				}
			})
			return
		}
		a.fetchBody(m)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c)
			kit.Muted(c, locales.ReaderLoadingBody())
		})
		return
	}
	if b.HTML != "" {
		a.htmlBody(c, m, b)
		return
	}
	plain := b.Text
	flowed := m.Structure.Text != nil && m.Structure.Text.Flowed
	if strings.TrimSpace(plain) == "" {
		kit.Muted(c, locales.ReaderNoBody())
		return
	}
	blocks, trimmed := mailmime.Blocks(plain, flowed), false
	if !r.quotes[m.ID] {
		blocks, trimmed = mailmime.Trim(blocks)
	}
	ui.Column(c).FillWidth().Gap(8).Selectable().Children(func() {
		for _, blk := range blocks {
			if blk.Depth == 0 {
				linkified(c, blk.Text)
				continue
			}
			ui.Column(c).BorderWidth(0, 0, 0, 2).BorderColor(t.Border).PaddingStart(12).
				MarginStart(float32(12 * (blk.Depth - 1))).TextColor(t.TextMuted).Children(func() { linkified(c, blk.Text) })
		}
	})
	a.quoteButton(c, m, trimmed)
}

// quoteButton shows or hides the quotation a message ends with, which
// repeats the messages before it.
func (a *App) quoteButton(c *ui.Context, m store.Message, trimmed bool) {
	r := &a.reader
	if !trimmed && !r.quotes[m.ID] {
		return
	}
	label := locales.ReaderShowQuote()
	if r.quotes[m.ID] {
		label = locales.ReaderHideQuote()
	}
	t := c.Theme()
	b := kit.Button(c.Key("quote"), "").Label(label).Tooltip(label).Padding(0, 6).Height(16).Radius(4).Background(t.Text.Alpha(.08)).Border(0, ui.Transparent).AlignSelf(ui.Start)
	if b.Hovered() {
		b.Background(t.Text.Alpha(.14))
	}
	b.Children(func() { ui.Icon(c, iconMore).Size(16, 16).TextColor(t.TextMuted) })
	if b.Clicked() {
		r.quotes[m.ID] = !r.quotes[m.ID]
	}
}

// links finds the addresses of web pages in plain text.
var links = regexp.MustCompile("https?://[^\\s<>\"'（）【】「」，。]+")

// linkified shows plain text with its web addresses as links.
func linkified(c *ui.Context, text string) {
	spans := links.FindAllStringIndex(text, -1)
	if len(spans) == 0 {
		ui.Text(c, text)
		return
	}
	ui.RichText(c).Children(func() {
		at := 0
		for _, s := range spans {
			url := strings.TrimRight(text[s[0]:s[1]], ".,;:!?)]")
			if s[0] > at {
				ui.Text(c, text[at:s[0]])
			}
			kit.Link(c, url, url)
			at = s[0] + len(url)
		}
		if at < len(text) {
			ui.Text(c, text[at:])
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
	thread := r.thread
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		err := e.FetchBody(ctx, m)
		if err == nil {
			return
		}
		a.update(func() {
			if r.thread == thread {
				delete(r.fetch, m.ID)
				r.errs[m.ID] = errorText(err)
			}
		})
	}()
}

func (a *App) htmlBody(c *ui.Context, m store.Message, b store.Body) {
	r := &a.reader
	t := c.Theme()
	remote := a.showsRemote(m)
	trim := !r.quotes[m.ID]
	key := docKey{m.ID, t.Dark, remote, trim}
	doc, ok := r.docs[key]
	if !ok {
		link := t.Accent
		if t.Dark {
			link = t.Accent.Mix(ui.Hex("#ffffff"), .45)
		}
		doc = mailmime.Prepare(b.HTML, mailmime.Options{
			CIDBase: "cid/",
			Remote:  remote,
			Trim:    trim,
			Theme:   mailmime.Theme{Text: css(t.Text), Link: css(link), Quote: css(t.TextMuted.Alpha(.4)), Page: css(t.Background), Dark: t.Dark},
		})
		r.docs[key] = doc
	}
	if doc.Remote > 0 && !remote {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(t.Radius).Background(t.Surface).Children(func() {
			ui.Icon(c, iconImage).TextColor(t.TextMuted)
			kit.Muted(c, locales.ReaderRemoteHidden()).Grow(1)
			if kit.Button(c, locales.ReaderShowImages()).Clicked() {
				r.remote[m.ID] = true
			}
			if m.From.Addr != "" && kit.Button(c, locales.ReaderAlwaysShowImages()).Clicked() {
				a.settings.RemoteFrom = append(a.settings.RemoteFrom, m.From.Addr)
				a.saveSettings()
			}
		})
	}
	slot := a.web.acquire(m.ID)
	if slot == nil {
		a.makeWebView()
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c)
			kit.Muted(c, locales.ReaderPreparing())
		})
		return
	}
	slot.show(doc.HTML, fmt.Sprintf("fumi://localhost/m%d/", m.ID))
	ui.WebView(c, slot.view).AlignSelf(ui.Stretch).Height(max(slot.height, 48))
	a.quoteButton(c, m, doc.Trimmed)
}

// showsRemote tells a message whose remote images load.
func (a *App) showsRemote(m store.Message) bool {
	return !a.settings.AskRemote || a.reader.remote[m.ID] || slices.Contains(a.settings.RemoteFrom, m.From.Addr)
}

func (a *App) attachments(c *ui.Context, m store.Message) {
	r := &a.reader
	if len(m.Structure.Attachments) == 0 {
		return
	}
	ui.Row(c).Wrap().Gap(12).AlignItems(ui.End).Children(func() {
		for i, p := range m.Structure.Attachments {
			name := p.Name
			if name == "" {
				name = locales.ReaderAttachmentNumber(i + 1)
			}
			key := fmt.Sprintf("%d/%v", m.ID, p.Path)
			ui.Column(c.Key(key + "/card")).Gap(4).Children(func() {
				// A picture shows small above its name, as Gmail's.
				if th := a.thumbOf(m, p, key); th.src != nil {
					pic := kit.Button(c.Key(key+"/thumb"), "").Label(locales.ReaderOpenAttachment(name)).Tooltip(name).Padding(0).Radius(c.Theme().Radius).ClipY()
					pic.Children(func() { ui.Image(c, th.src).Size(th.w, th.h) })
					if pic.Clicked() {
						a.openAttachment(m, p, key, name)
					}
				}
				ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
					btn := kit.Button(c.Key(key), "").Label(locales.ReaderOpenAttachment(name)).Tooltip(name).Disabled(r.getting[key])
					btn.Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							if r.getting[key] {
								ui.Spinner(c)
							} else {
								ui.Icon(c, iconPaperclip)
							}
							ui.Text(c, name).SingleLine().MaxWidth(220)
							kit.Muted(c, size(p.Size))
						})
					})
					btn.ContextMenu(func(menu *ui.Menu) {
						if menu.Item(locales.ReaderOpen()).Chosen() {
							a.openAttachment(m, p, key, name)
						}
						if menu.Item(locales.ReaderSaveAs()).Chosen() {
							a.saveAttachment(m, p, key, name)
						}
					})
					if btn.Clicked() {
						a.openAttachment(m, p, key, name)
					}
					if kit.IconButton(c, key+"/save", iconDownload, locales.ReaderSaveAttachmentAs(name), locales.ReaderSaveAs()).Disabled(r.getting[key]).Clicked() {
						a.saveAttachment(m, p, key, name)
					}
				})
			})
		}
	})
}

// thumbOf returns the picture of an image attached, fetching it the first
// time it shows.
func (a *App) thumbOf(m store.Message, p mailmime.Part, key string) thumb {
	r := &a.reader
	if !strings.HasPrefix(p.Type, "image/") || p.Size > 10<<20 {
		return thumb{}
	}
	if th, ok := r.thumbs[key]; ok {
		return th
	}
	e := a.engine(m.Account)
	if e == nil {
		return thumb{}
	}
	r.thumbs[key] = thumb{}
	thread := r.thread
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
		a.update(func() {
			if r.thread == thread {
				r.thumbs[key] = th
			}
		})
	}()
	return thumb{}
}

// openAttachment fetches an attachment into the cache and opens it with
// the app the system has for it.
func (a *App) openAttachment(m store.Message, p mailmime.Part, key, name string) {
	r := &a.reader
	e := a.engine(m.Account)
	if e == nil {
		return
	}
	r.getting[key] = true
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
		a.update(func() {
			delete(r.getting, key)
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
		a.update(func() { r.getting[key] = true })
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		data, err := e.FetchPart(ctx, m, p)
		if err == nil {
			err = os.WriteFile(path, data, 0o644)
		}
		a.update(func() {
			delete(r.getting, key)
			if err != nil {
				a.fail(func() string { return locales.ReaderSaveFailed(errorText(err)) })
				return
			}
			a.toasts = append(a.toasts, func() ui.Toast { return ui.Toast{Title: locales.ReaderSavedTo(path), Type: "success"} })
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

func (a *App) saveSettings() {
	if err := a.settings.Save(); err != nil {
		log.Printf("settings: %v", err)
	}
}
