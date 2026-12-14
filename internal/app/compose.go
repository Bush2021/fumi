package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"
	"github.com/emersion/go-message/mail"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// maxAttachments is how much a message may carry: about what servers take
// once base64 grows it by a third.
const maxAttachments = 25 << 20

// attachment is a file a composer sends.
type attachment struct {
	name, typ string
	data      []byte
}

// focusTarget is the field a composer's view focuses as it is made.
type focusTarget int

const (
	focusNone focusTarget = iota
	focusFirst
	focusBody
)

// composer is a message being written, in a window of its own or below the
// thread it replies in.
type composer struct {
	account     string
	from        string // the address it is sent from, the account's own when empty
	to, cc, bcc *ui.Signal[[]string]
	queries     [3]*ui.Signal[string] // what each address field is typing
	active      *ui.Signal[int]       // the field typed in last
	asked       string
	found       *ui.Signal[[]string] // suggestions for what is typed
	foundFor    string               // the query found answers, behind asked while it is looked up
	showCc      *ui.Signal[bool]
	showBcc     *ui.Signal[bool]
	// expanded shows the fields of a reply below its thread, which
	// otherwise says on one line whom it goes to; showFormat shows its
	// formatting toolbar.
	expanded   *ui.Signal[bool]
	showFormat *ui.Signal[bool]
	subject    *ui.Signal[string]
	doc        *richtext.Document
	quote      mailout.Quote
	quoting    *ui.Signal[bool] // the quote's body is being fetched
	showQuote  *ui.Signal[bool]
	inReplyTo  string
	refs       []string
	answers    int64
	thread     int64    // the thread it replies in, below which it shows
	home       string   // the account of that thread
	archived   undoPart // the archive of that thread, made with the send
	archivedIn int64    // the mailbox of the list the thread left, 0 when it was not there
	files      *ui.Signal[[]attachment]
	fetching   *ui.Signal[int]       // attachments being read or fetched
	queuing    *ui.Signal[bool]      // the message is being put in the outbox
	scheduling *ui.Signal[bool]      // the dialog choosing when to send shows
	asking     *ui.Signal[sendCheck] // what the dialog before sending asks about
	pending    sending               // the send it holds
	remind     *ui.Signal[int]       // days to wait for a reply before telling, 0 for never
	when       *ui.Signal[time.Time] // the time it chooses
	err        *ui.Signal[string]
	// touched counts the changes of the sender, which autosave follows
	// with the rest.
	touched *ui.Signal[int]
	win     *mygo.Window
	focus   focusTarget
	// first is the To field, body the editor; tokens are how many
	// addresses each field held.
	first, body, subjectEl ui.Element
	tokens                 [3]int
	bar                    formatBar
	sig                    string // the signature at the end of the text, as put there
	// naming shows the dialog that names a template.
	naming                    *ui.Signal[bool]
	templateName, templateErr *ui.Signal[string]
	// discarding closes once the copies of the draft on the servers are
	// deleted, which a message taken back from the outbox waits for
	// before it saves the draft there again.
	discarding chan struct{}

	messageID   string // the draft's and then the message's, without angle brackets
	seen        string // the state of the composer last looked at
	changedAt   time.Time
	localDirty  bool      // changed since the draft was last written to disk
	serverDirty bool      // changed since it was last put on the server
	uploaded    time.Time // the date of the copy last put on the server
	saving      bool
	onServers   []string // accounts whose Drafts mailbox got a copy of the draft
	sent        bool
	dropped     bool
}

func addresses(list []string) *ui.Signal[[]string] { return ui.NewSignalFunc(list, slices.Equal) }

func newComposer(account string, body richtext.Text) *composer {
	cm := &composer{account: account, doc: richtext.NewDocument(body),
		to: addresses(nil), cc: addresses(nil), bcc: addresses(nil), active: ui.NewSignal(0),
		found: addresses(nil), showCc: ui.NewSignal(false), showBcc: ui.NewSignal(false),
		expanded: ui.NewSignal(false), showFormat: ui.NewSignal(false), subject: ui.NewSignal(""),
		quoting: ui.NewSignal(false), showQuote: ui.NewSignal(false), files: ui.NewSignalFunc([]attachment(nil), nil),
		fetching: ui.NewSignal(0), queuing: ui.NewSignal(false), scheduling: ui.NewSignal(false), asking: ui.NewSignal(sendCheck(0)), remind: ui.NewSignal(0),
		when: ui.NewSignal(time.Time{}), err: ui.NewSignal(""), touched: ui.NewSignal(0), bar: newFormatBar(),
		naming: ui.NewSignal(false), templateName: ui.NewSignal(""), templateErr: ui.NewSignal("")}
	for i := range cm.queries {
		cm.queries[i] = ui.NewSignal("")
	}
	return cm
}

// empty tells a composer with nothing the user put in it.
func (cm *composer) empty() bool {
	body := strings.TrimSuffix(cm.doc.Text().String(), cm.sig)
	return cm.recipients() == 0 && strings.TrimSpace(body) == "" && len(cm.files.Peek()) == 0
}

func (cm *composer) recipients() int {
	return len(cm.to.Peek()) + len(cm.cc.Peek()) + len(cm.bcc.Peek())
}

// bodyFocused tells whether the editor has the focus.
func (cm *composer) bodyFocused() bool { return cm.body.Valid() && cm.body.FocusWithin() }

// addressToken is how an address shows in an address field.
func addressToken(a store.Address) string {
	if a.Name == "" {
		return a.Addr
	}
	return a.Name + " <" + a.Addr + ">"
}

func parseToken(s string) (*mail.Address, error) {
	s = strings.TrimSpace(s)
	// The name goes as the field shows it, though unquoted: "Doe, Jane"
	// and "Aki (work)" are not names to a parser of headers.
	if i := strings.LastIndexByte(s, '<'); i > 0 && strings.HasSuffix(s, ">") {
		if a, err := mail.ParseAddress(s[i:]); err == nil {
			a.Name = strings.Trim(strings.TrimSpace(s[:i]), `"`)
			return a, nil
		}
	}
	if a, err := mail.ParseAddress(s); err == nil {
		return a, nil
	}
	if strings.Count(s, "@") == 1 && !strings.ContainsAny(s, " <>,;") {
		return &mail.Address{Address: s}, nil
	}
	return nil, errors.New(locales.ComposeNotAddress(s))
}

func parseTokens(list []string) ([]*mail.Address, error) {
	var out []*mail.Address
	for _, s := range list {
		a, err := parseToken(s)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// replyKind is how a composer starts from a message.
type replyKind int

const (
	replyOne replyKind = iota
	replyAll
	forward
)

// startFrom makes a composer replying to or forwarding m, a message of
// acc's, from the address of acc's the message went to.
func startFrom(acc config.Account, m store.Message, kind replyKind) *composer {
	cm := newComposer(acc.ID, richtext.NewText(""))
	own := map[string]bool{}
	for _, id := range acc.Identities() {
		own[strings.ToLower(id.Email)] = true
	}
	mine := own[strings.ToLower(m.From.Addr)]
	if mine {
		cm.from = strings.ToLower(m.From.Addr)
	} else {
		for _, r := range slices.Concat(m.Recipients.To, m.Recipients.Cc) {
			if own[strings.ToLower(r.Addr)] {
				cm.from = strings.ToLower(r.Addr)
				break
			}
		}
	}
	if kind == forward {
		cm.subject.Set(mailout.ForwardSubject(m.Subject))
		cm.quote = mailout.Quote{Forward: true,
			Intro: locales.ComposeForwardIntro(addressToken(m.From), longDate(m.Date), m.Subject, addressList(m.Recipients.To))}
		return cm
	}
	cm.subject.Set(mailout.ReplySubject(m.Subject))
	cm.inReplyTo = m.MessageID
	cm.refs = store.MessageIDs(m.References)
	if m.MessageID != "" {
		cm.refs = append(cm.refs, m.MessageID)
	}
	cm.answers = m.ID
	seen := maps.Clone(own)
	var to, cc []string
	add := func(list *[]string, as []store.Address) {
		for _, a := range as {
			if k := strings.ToLower(a.Addr); k != "" && !seen[k] {
				seen[k] = true
				*list = append(*list, addressToken(a))
			}
		}
	}
	switch {
	case mine:
		// A reply to one's own message goes on to whom it went.
		seen[cm.from] = false
		add(&to, m.Recipients.To)
	case len(m.Recipients.ReplyTo) > 0:
		add(&to, m.Recipients.ReplyTo)
	default:
		add(&to, []store.Address{m.From})
	}
	if kind == replyAll {
		seen[cm.from] = true
		// Those it went to stay in To, as Gmail and Outlook keep them.
		if !mine {
			add(&to, m.Recipients.To)
		}
		add(&cc, m.Recipients.Cc)
		cm.showCc.Set(len(cc) > 0)
	}
	cm.to.Set(to)
	cm.cc.Set(cc)
	cm.quote = mailout.Quote{Intro: locales.ComposeReplyIntro(longDate(m.Date), addressToken(m.From))}
	return cm
}

// withBody gives a composer's quote the body of the message it quotes.
func (cm *composer) withBody(b store.Body, inline []mailout.Inline) {
	cm.quote.HTML = b.HTML
	cm.quote.Text = b.Text
	if cm.quote.Text == "" {
		cm.quote.Text = mailmime.HTMLText(b.HTML)
	}
	cm.quote.Inline = inline
	cm.quoting.Set(false)
}

// compose opens a window to write a new message from the account the list
// shows, or that of the thread open.
func (a *App) compose() {
	account := a.list.src.Peek().account
	if msgs := a.reader.msgs.Peek(); account == "" && len(msgs) > 0 {
		account = msgs[0].Account
	}
	if account == "" && len(a.accounts.List) > 0 {
		account = a.accounts.List[0].ID
	}
	if account == "" {
		return
	}
	cm := newComposer(account, richtext.NewText(""))
	a.sign(cm)
	cm.focus = focusFirst
	a.openComposer(cm)
}

// reply starts a reply to, or a forward of, the latest message of the
// thread the reader shows, below it.
func (a *App) reply(kind replyKind) {
	r := a.rd()
	msgs := r.msgs.Peek()
	i := len(msgs) - 1
	for i >= 0 && a.isDraft(msgs[i]) {
		i--
	}
	if i < 0 {
		return
	}
	a.replyMessage(msgs[i], kind)
}

// readAnswered marks the thread of a reader read as the user answers it:
// answering tells it was read, whatever the wait for it.
func (a *App) readAnswered(r *reader, account string) {
	if r.reading != nil || a.readDelay() < 0 {
		a.readOpen(r, account, r.thread.Peek(), r.mailbox)
	}
}

// replyMessage starts a reply to m or a forward of it, below the thread
// open.
func (a *App) replyMessage(m store.Message, kind replyKind) {
	r := a.rd()
	acc, ok := a.account(m.Account)
	if !ok {
		return
	}
	// A thread in a window of its own is answered in another.
	apart := r != &a.reader
	if old := a.inline.Peek(); !apart && old != nil && !old.empty() {
		// What was being written keeps on in a window.
		a.openComposer(old)
	}
	a.readAnswered(r, m.Account)
	cm := startFrom(acc, m, kind)
	a.sign(cm)
	cm.thread, cm.home = r.thread.Peek(), m.Account
	cm.quoting.Set(true)
	if kind == forward {
		cm.expanded.Set(true)
		cm.focus = focusFirst
	} else {
		cm.focus = focusBody
	}
	if apart {
		a.openComposer(cm)
	} else {
		a.inline.Set(cm)
	}
	e := a.engine(m.Account)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		b, ok, err := a.store.Body(m.ID)
		if (!ok || err != nil) && e != nil {
			if err = e.FetchBody(ctx, m); err == nil {
				b, ok, err = a.store.Body(m.ID)
				m = a.withParts(m)
			}
		}
		var inline []mailout.Inline
		var imgErr error
		if err == nil && ok {
			inline, imgErr = a.quotedImages(ctx, e, m, b.HTML)
		}
		a.post(func() {
			if kind == forward && e != nil {
				a.forwardAttachments(cm, e, m)
			}
			if err != nil || !ok {
				cm.quoting.Set(false)
				cm.err.Set(locales.ComposeQuoteNotLoaded())
				return
			}
			cm.withBody(b, inline)
			if imgErr != nil {
				cm.err.Set(locales.ComposeQuoteImagesNotLoaded(errorText(imgErr)))
			}
		})
	}()
}

// withParts returns m as the cache has it once its body is fetched: Gmail
// and Graph list a message without its parts, which the body tells.
func (a *App) withParts(m store.Message) store.Message {
	if fresh, ok, err := a.store.Message(m.ID); err == nil && ok {
		return fresh
	}
	return m
}

// forwardAttachments fetches the files of the message a forward carries.
func (a *App) forwardAttachments(cm *composer, e backend.Engine, m store.Message) {
	for _, p := range m.Structure.Attachments {
		cm.fetching.Update(func(n int) int { return n + 1 })
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			data, err := e.FetchPart(ctx, m, p)
			cancel()
			a.post(func() {
				cm.fetching.Update(func(n int) int { return n - 1 })
				if err != nil {
					cm.err.Set(locales.ComposeAttachmentNotLoaded(p.Name, errorText(err)))
					return
				}
				cm.files.Set(append(slices.Clone(cm.files.Peek()), attachment{p.Name, p.Type, data}))
			})
		}()
	}
}

// replyApart starts a reply or a forward in a window of its own.
func (a *App) replyApart(kind replyKind) {
	a.reply(kind)
	if cm := a.inline.Peek(); cm != nil && cm.thread == a.reader.thread.Peek() {
		a.openComposer(cm)
	}
}

// pendingReply is a reply to start once its thread opens.
type pendingReply struct {
	thread int64
	kind   replyKind
}

// replyTo starts a reply to, or a forward of, a thread of the list, which
// opens in the reader first.
func (a *App) replyTo(thread int64, kind replyKind) {
	if a.reader.thread.Peek() == thread && a.reader.loaded.Peek() {
		a.reply(kind)
		return
	}
	if slices.Contains(a.list.threads.Peek(), thread) {
		a.replyNext = pendingReply{thread, kind}
		a.list.choose(thread)
	}
}

// quotedImages are the pictures the HTML of m shows by "cid:" URLs, which
// a reply or a forward of it must carry for its quote to show them.
func (a *App) quotedImages(ctx context.Context, e backend.Engine, m store.Message, html string) ([]mailout.Inline, error) {
	var out []mailout.Inline
	var errs []error
	for _, p := range m.Structure.Related {
		if p.ContentID == "" || !strings.Contains(html, "cid:"+p.ContentID) {
			continue
		}
		typ, data, ok := a.store.InlinePart(m.ID, p.ContentID)
		if !ok && e != nil {
			var err error
			if data, err = e.FetchPart(ctx, m, p); err != nil {
				errs = append(errs, err)
				continue
			}
			typ, ok = p.Type, true
		}
		if ok {
			out = append(out, mailout.Inline{ContentID: p.ContentID, Name: p.Name, Type: typ, Data: data})
		}
	}
	return out, errors.Join(errs...)
}

// openComposer shows a composer in a window of its own.
func (a *App) openComposer(cm *composer) {
	if a.inline.Peek() == cm {
		a.inline.Set(nil)
	}
	if cm.win != nil {
		cm.win.Focus()
		return
	}
	title := func() string {
		if sub := cm.subject.Peek(); sub != "" {
			return sub
		}
		return locales.ComposeNewMessage()
	}
	cm.win = mygo.NewWindow(kitWindow(mygo.WindowOptions{
		Title: title(), Width: 760, Height: 680, MinWidth: 480, MinHeight: 420,
		Content: ui.View(func() {
			kit.Apply()
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), kit.TopPadding(kit.PageSide, kit.PageSide, kit.PageSide)).Children(func() {
				a.composerView(cm)
			})
			// Escape keeps the draft and closes, as Gmail's; a menu or a
			// dialog open takes it first.
			ui.Shortcut(0, ui.KeyEscape, func() {
				if cm.win != nil {
					cm.win.Close()
				}
			})
		}),
	}))
	relabel := mygo.App.OnLocaleChanged(func(string) { cm.win.SetTitle(title()) })
	cm.win.OnClosed(func() {
		relabel()
		cm.win = nil
		a.post(func() {
			a.composers.Set(slices.DeleteFunc(slices.Clone(a.composers.Peek()), func(x *composer) bool { return x == cm }))
		})
		a.keepDraft(cm)
	})
	a.composers.Set(append(slices.Clone(a.composers.Peek()), cm))
	cm.win.Show()
}

// discard gives a composer up, and its draft with it.
func (a *App) discard(cm *composer) {
	a.dropDraft(cm)
	a.closeComposer(cm)
}

// closeComposer ends a composer, sent or given up.
func (a *App) closeComposer(cm *composer) {
	if a.inline.Peek() == cm {
		a.inline.Set(nil)
	}
	if cm.win != nil {
		cm.win.Close()
	}
}

var (
	composerInline = s.Of(s.Width(s.Fill), s.Gap(10), s.Padding(12), s.Radius(kit.PanelRadius), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	composerApart  = s.Of(s.Width(s.Fill), s.Gap(10), s.Grow(1))
	editorInline   = s.Of(s.Width(s.Fill), s.Height(240))
	editorApart    = s.Of(s.Width(s.Fill), s.Grow(1), s.MinHeight(160))
)

func (a *App) composerView(cm *composer) {
	c := ui.Current()
	inline := cm.win == nil
	look, editorLook := composerApart, editorApart
	if inline {
		look, editorLook = composerInline, editorInline
	}
	a.autosave(cm)
	a.lookUp(cm)
	a.scheduleDialog(cm)
	a.checkDialog(cm)
	a.templateDialog(cm)
	ui.Column().Key("composer").Style(look).
		OnShortcut(ui.Cmd, ui.KeyEnter, func() { a.send(cm, time.Time{}) }).
		OnShortcut(ui.Cmd|ui.Shift, ui.KeyEnter, func() {
			if a.canSendArchive(cm) {
				a.sendAs(cm, sending{archive: true})
			}
		}).
		OnFileDrop(func(files []string) { a.insertFiles(cm, files) }).
		Children(func() {
			ui.DynamicOn(func() bool {
				return inline && !cm.expanded.Get() && len(cm.to.Get())+len(cm.cc.Get())+len(cm.bcc.Get()) > 0 &&
					badAddress(cm.to.Get(), cm.cc.Get(), cm.bcc.Get()) == ""
			}, func(short bool) {
				if short {
					a.recipientLine(cm)
				} else {
					a.headerFields(cm)
				}
			})
			// Ctrl+K opens the link popover of the toolbar, which shows for it.
			ui.Show(func() bool { return !inline || cm.showFormat.Get() || cm.bar.linkOpen.Get() }, func() {
				formatToolbar(cm.doc, &cm.bar, &cm.body, func() { a.pickImages(cm) })
			})
			body := richtext.Editor(cm.doc, richtext.EditorOptions{
				Label: locales.ComposeBody(), Placeholder: locales.ComposeBodyPlaceholder(),
				OnLinkCommand: func() { cm.bar.openLink(cm.doc) },
				OnKey: func(key ui.Key, mods ui.Modifiers) bool {
					return key == ui.KeyV && mods == ui.Cmd && a.pasteInto(cm, c)
				},
				OnCommand: func(name string) bool { return name == "paste" && a.pasteInto(cm, c) },
			}).Key("body").Style(editorLook).Ref(&cm.body)
			if cm.focus == focusBody {
				cm.focus = focusNone
				body.AutoFocus()
			}
			a.quoteView(cm)
			a.composerFiles(cm)
			ui.Show(func() bool { return cm.err.Get() != "" }, func() {
				ui.Text(cm.err).Style(s.TextColor(s.Palette.Danger)).Selectable()
			})
			a.composerButtons(cm, inline)
		})
}

// headerFields are the sender, the address fields and the subject.
func (a *App) headerFields(cm *composer) {
	ui.Dynamic(func() { a.fromRow(cm) })
	headerRow(locales.To(), func() {
		a.addressField(cm, 0, locales.To(), cm.to).Style(s.Grow(1))
		ui.Show(func() bool { return !cm.showCc.Get() }, func() {
			textButton("show-cc", locales.Cc()).OnClick(func() { cm.showCc.Set(true) })
		})
		ui.Show(func() bool { return !cm.showBcc.Get() }, func() {
			textButton("show-bcc", locales.Bcc()).OnClick(func() { cm.showBcc.Set(true) })
		})
	})
	ui.Show(cm.showCc, func() {
		headerRow(locales.Cc(), func() { a.addressField(cm, 1, locales.Cc(), cm.cc).Style(s.Grow(1)) })
	})
	ui.Show(cm.showBcc, func() {
		headerRow(locales.Bcc(), func() { a.addressField(cm, 2, locales.Bcc(), cm.bcc).Style(s.Grow(1)) })
	})
	bad := func() string { return badAddress(cm.to.Get(), cm.cc.Get(), cm.bcc.Get()) }
	ui.Show(func() bool { return bad() != "" }, func() {
		ui.Text(bad).Style(s.TextColor(s.Palette.Danger), s.PaddingStart(56)).Selectable()
	})
	headerRow(locales.Subject(), func() {
		ui.TextInput(cm.subject).Key("subject").Label(locales.Subject()).Style(s.Grow(1)).Ref(&cm.subjectEl)
	})
}

// fromRow chooses the address a composer sends from, when there is more
// than one.
func (a *App) fromRow(cm *composer) {
	type sender struct {
		account string
		config.Identity
	}
	var senders []sender
	var labels []string
	from := ""
	for _, acc := range a.shownAccounts.Get().List {
		for _, id := range acc.Identities() {
			label := addressToken(store.Address{Name: id.Name, Addr: id.Email})
			senders, labels = append(senders, sender{acc.ID, id}), append(labels, label)
			if acc.ID == cm.account && (from == "" || strings.EqualFold(id.Email, cm.from)) {
				from = label
			}
		}
	}
	if len(senders) < 2 {
		return
	}
	chosen := ui.NewSignal(from)
	headerRow(locales.From(), func() {
		kit.Select(chosen, labels, func() {
			snd := senders[slices.Index(labels, chosen.Peek())]
			changed := snd.account != cm.account
			cm.account, cm.from = snd.account, strings.ToLower(snd.Email)
			cm.touched.Update(func(n int) int { return n + 1 })
			if changed {
				a.resign(cm)
			}
		}).Style(s.Grow(1))
	})
}

func (a *App) composerFiles(cm *composer) {
	c := ui.Current()
	radius := func() float32 { return c.Theme().Radius }
	ui.Show(func() bool { return len(cm.files.Get()) > 0 || cm.fetching.Get() > 0 }, func() {
		ui.Row().Style(s.Wrap(true), s.Gap(8)).Children(func() {
			ui.Dynamic(func() {
				for i, f := range cm.files.Get() {
					ui.Row().Key(fmt.Sprint("file", i)).Style(s.Gap(6), s.Align(s.Center), s.Padding(4, 6, 4, 10), s.Radius(radius), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
						ui.Icon(iconPaperclip).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
						ui.Text(f.name).Style(s.SingleLine(true), s.MaxWidth(220))
						kit.Muted(size(uint32(len(f.data))))
						kit.IconButton("remove", iconClose, locales.ComposeRemoveFile(f.name), "").OnClick(func() {
							cm.files.Set(slices.Delete(slices.Clone(cm.files.Peek()), i, i+1))
						})
					})
				}
			})
			ui.Show(func() bool { return cm.fetching.Get() > 0 }, func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Spinner()
					kit.Muted(locales.ComposeLoadingAttachments())
				})
			})
		})
	})
}

func (a *App) composerButtons(cm *composer, inline bool) {
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		busy := func() bool { return cm.quoting.Get() || cm.fetching.Get() > 0 || cm.queuing.Get() }
		send := ui.PrimarySplitButton(locales.ComposeSend())
		send.Button.Key("send").Disabled(busy).Tooltip(ui.ShortcutText(ui.Cmd, ui.KeyEnter)).OnClick(func() { a.send(cm, time.Time{}) })
		send.Arrow.Label(locales.ComposeScheduleSend()).Disabled(busy).Menu(func(m *ui.Menu) {
			now := time.Now()
			for _, t := range laterTimes(now) {
				m.Item(scheduleText(t, now)).OnClick(func() {
					a.send(cm, t)
				})
			}
			m.Separator()
			m.Item(locales.PickDateTime()).OnClick(func() {
				cm.when.Set(laterTimes(now)[0])
				cm.scheduling.Set(true)
			})
		})
		ui.Show(func() bool { return a.shownSettings.Get().SendArchive && a.canSendArchive(cm) }, func() {
			kit.Button(locales.ComposeSendArchive()).Key("send-archive").Disabled(busy).Tooltip(ui.ShortcutText(ui.Cmd|ui.Shift, ui.KeyEnter)).
				OnClick(func() { a.sendAs(cm, sending{archive: true}) })
		})
		kit.IconButton("attach", iconPaperclip, locales.ComposeAttachFiles(), locales.ComposeAttachFiles()).OnClick(func() { a.pickFiles(cm) })
		if inline {
			kit.IconButton("format", iconFormat, locales.ComposeFormatting(), "").OnClick(func() { cm.showFormat.Set(!cm.showFormat.Peek()) })
		}
		a.templateButton(cm)
		remindButton(cm)
		ui.Spacer()
		if inline {
			kit.IconButton("pop-out", iconPopOut, locales.ComposePopOut(), locales.ComposePopOut()).OnClick(func() { a.openComposer(cm) })
		}
		kit.IconButton("discard", iconTrash, locales.ComposeDiscard(), locales.ComposeDiscardDraft()).OnClick(func() { a.discard(cm) })
	})
}

// scheduleDialog chooses the day and the time to send a message at.
func (a *App) scheduleDialog(cm *composer) {
	ui.Dialog(cm.scheduling, func(panel ui.Element) {
		ui.Column().Style(s.Width(360), s.Gap(16)).Children(func() {
			ui.Text(locales.ComposeScheduleSend()).Style(s.FontSize(20), s.FontWeight(600))
			ui.Row().Style(s.Gap(12)).Children(func() {
				ui.Field(locales.Date(), func() {
					ui.DateInput(cm.when).Key("day").Label(locales.Date())
				}).Style(s.Grow(1))
				ui.Field(locales.Time(), func() {
					ui.TimeInput(cm.when).Key("time").Label(locales.Time())
				})
			})
			past := func() bool { return !cm.when.Get().After(time.Now()) }
			ui.Show(past, func() {
				ui.Text(locales.ComposeTimePassed()).Style(s.TextColor(s.Palette.Danger))
			}, func() {
				note := locales.ComposeScheduleNoteTray()
				if runtime.GOOS == "darwin" {
					note = locales.ComposeScheduleNoteMenuBar()
				}
				kit.Muted(note)
			})
			ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
				kit.Button(locales.Cancel()).OnClick(func() { cm.scheduling.Set(false) })
				ui.PrimaryButton(locales.ComposeScheduleSend()).Disabled(past).OnClick(func() {
					cm.scheduling.Set(false)
					a.send(cm, cm.when.Peek())
				})
			})
		})
	})
}

// recipientLine says on one line whom a reply below its thread goes to;
// a click shows its fields, the subject's too.
func (a *App) recipientLine(cm *composer) {
	c := ui.Current()
	open := func() {
		cm.focus = focusFirst
		cm.expanded.Set(true)
	}
	ui.Row().Key("recipients").Style(s.Gap(8), s.Align(s.Center), s.MinHeight(34), s.Padding(0, 8), s.Radius(func() float32 { return c.Theme().Radius }),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover))).
		Focusable().Label(locales.ComposeRecipientsAndSubject()).OnClick(open).OnShortcut(0, ui.KeyEnter, open).
		Children(func() {
			kit.Muted(locales.ComposeSendTo()).Style(s.NoShrink(true))
			ui.Text(func() string { return recipientSummary(slices.Concat(cm.to.Get(), cm.cc.Get(), cm.bcc.Get())) }).Style(s.SingleLine(true), s.MinWidth(0))
		})
}

// recipientSummary names the first few of a message's recipients, and
// how many there are.
func recipientSummary(tokens []string) string {
	names := make([]string, 0, 3)
	for _, tok := range tokens[:min(3, len(tokens))] {
		name := tok
		if a, err := parseToken(tok); err == nil && a.Name != "" {
			name = a.Name
		} else if err == nil {
			name = a.Address
		}
		names = append(names, name)
	}
	s := strings.Join(names, locales.ComposeListSeparator())
	if len(tokens) > 3 {
		s = locales.ComposeRecipientsMore(s, len(tokens))
	}
	return s
}

// headerRow is a row of the composer's header: label in a column of its
// own before the field, as mail clients set To, Cc and Subject.
func headerRow(label string, field func()) {
	ui.Row().Key("row-"+label).Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
		ui.Row().Style(s.Width(48), s.Height(34), s.Align(s.Center)).Children(func() { kit.Muted(label) })
		field()
	})
}

// addressField is a field of addresses, which suggests those the account
// knows as they are typed.
func (a *App) addressField(cm *composer, i int, label string, list *ui.Signal[[]string]) ui.Element {
	suggestions := func() []string {
		if cm.active.Get() != i {
			return nil
		}
		return cm.found.Get()
	}
	f := ui.TokenField(list, suggestions).Query(cm.queries[i]).Label(label)
	if i == 0 && cm.focus == focusFirst {
		cm.focus = focusNone
		f.AutoFocus()
	}
	cm.tokens[i] = len(list.Peek())
	el := f.Key(fmt.Sprint("addr", i))
	if i == 0 {
		el.Ref(&cm.first)
	}
	return el.OnChange(func() {
		cm.active.Set(i)
		// Enter takes the first suggestion for what was typed, as Gmail's.
		got := list.Peek()
		if n := len(got); n > cm.tokens[i] {
			if last, found := got[n-1], cm.found.Peek(); cm.foundFor == last && len(found) > 0 {
				if _, err := parseToken(last); err != nil {
					got = slices.Clone(got)
					got[n-1] = found[0]
					list.Set(slices.Compact(got))
				}
			}
		}
		cm.tokens[i] = len(list.Peek())
	}).OnFocusLeave(func() {
		// Leaving the field takes what was typed, as Tab does in Gmail.
		cm.takeTyped(i, list)
	}).Invalid(func() bool {
		return slices.ContainsFunc(list.Get(), func(t string) bool { _, err := parseToken(t); return err != nil })
	})
}

// takeTyped makes what field i typed an address: the first suggestion
// for it, or itself when it is one.
func (cm *composer) takeTyped(i int, list *ui.Signal[[]string]) {
	q := strings.TrimSpace(cm.queries[i].Peek())
	found := cm.found.Peek()
	switch {
	case q == "":
		return
	case cm.foundFor == q && len(found) > 0:
		q = found[0]
	default:
		if _, err := parseToken(q); err != nil {
			return
		}
	}
	if !slices.Contains(list.Peek(), q) {
		list.Set(append(slices.Clone(list.Peek()), q))
	}
	cm.queries[i].Set("")
	cm.tokens[i] = len(list.Peek())
}

// badAddress says the first of the addresses that is not one.
func badAddress(lists ...[]string) string {
	for _, list := range lists {
		for _, t := range list {
			if _, err := parseToken(t); err != nil {
				return err.Error()
			}
		}
	}
	return ""
}

// lookUp finds the addresses of what the field typed in last types, once
// typing pauses.
func (a *App) lookUp(cm *composer) {
	c := ui.Current()
	const pause = 150 * time.Millisecond
	var cancel func()
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	for i, q := range cm.queries {
		ui.Watch(q.Get, func(v, prev string) {
			if v != prev && v != "" {
				cm.active.Set(i)
			}
		})
	}
	ui.Watch(func() string { return cm.queries[cm.active.Get()].Get() }, func(q, _ string) {
		if cancel != nil {
			cancel()
		}
		cancel = c.After(pause, func() {
			cancel = nil
			a.findContacts(cm, q)
		})
	})
}

func (a *App) findContacts(cm *composer, q string) {
	if q == cm.asked {
		return
	}
	cm.asked = q
	own := ""
	if acc, ok := a.account(cm.account); ok {
		own = acc.Email
	}
	account := cm.account
	go func() {
		found, err := a.store.Contacts(account, q, 8, own)
		if err != nil {
			log.Printf("contacts: %v", err)
		}
		a.post(func() {
			if cm.asked != q {
				return
			}
			cm.foundFor = q
			var list []string
			for _, f := range found {
				list = append(list, addressToken(store.Address{Name: f.Name, Addr: f.Addr}))
			}
			cm.found.Set(list)
		})
	}()
}

// quoteView shows, folded, the message a reply quotes or a forward
// carries, which goes below what the user wrote as it was.
func (a *App) quoteView(cm *composer) {
	if cm.quote.Intro == "" {
		return
	}
	ui.Show(cm.quoting, func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Spinner()
			kit.Muted(locales.ComposeLoadingOriginal())
		})
	}, func() {
		label := func() string {
			switch {
			case cm.showQuote.Get():
				return locales.ComposeHideOriginal()
			case cm.quote.Forward:
				return locales.ComposeShowForwarded()
			}
			return locales.ComposeShowOriginal()
		}
		kit.Button(label).Key("quote").Style(s.AlignSelf(s.Start)).OnClick(func() { cm.showQuote.Set(!cm.showQuote.Peek()) })
		ui.Show(cm.showQuote, func() {
			ui.Column().Style(s.BorderColor(s.Palette.Border), s.PaddingStart(12), s.TextColor(s.Palette.TextMuted), s.Gap(6), s.BorderWidth(0, 0, 0, 2)).Children(func() {
				ui.Text(cm.quote.Intro)
				ui.Text(strings.TrimSpace(cm.quote.Text)).Style(s.MaxLines(40))
			})
		})
	})
}

// pickFiles asks for files to attach.
func (a *App) pickFiles(cm *composer) {
	parent := cm.win
	if parent == nil {
		parent = a.win
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: parent, Title: locales.ComposeAttachFiles(), Multiple: true})
		if err != nil || len(paths) == 0 {
			return
		}
		a.post(func() { a.attachFiles(cm, paths) })
	}()
}

// attachFiles reads files into a composer, refusing what would make it too
// large to send.
func (a *App) attachFiles(cm *composer, paths []string) {
	total := cm.size()
	cm.fetching.Update(func(n int) int { return n + 1 })
	go func() {
		var add []attachment
		var errs []error
		for _, p := range paths {
			fi, err := os.Stat(p)
			if err == nil && fi.IsDir() {
				err = errors.New(locales.ComposeFolderNotAttachable())
			}
			if err == nil && total+int(fi.Size()) > maxAttachments {
				err = errors.New(locales.ComposeTooLarge())
			}
			var data []byte
			if err == nil {
				data, err = os.ReadFile(p)
			}
			if err != nil {
				errs = append(errs, errors.New(locales.ComposeFileError(filepath.Base(p), err.Error())))
				continue
			}
			total += len(data)
			add = append(add, attachment{filepath.Base(p), mailout.TypeOf(p), data})
		}
		a.post(func() {
			cm.fetching.Update(func(n int) int { return n - 1 })
			if len(add) > 0 {
				cm.files.Set(append(slices.Clone(cm.files.Peek()), add...))
			}
			if err := errors.Join(errs...); err != nil {
				cm.err.Set(err.Error())
			}
		})
	}()
}

// send puts a composer's message in the outbox, to go at, or once the
// user had a few seconds to take it back with at zero. The composer closes
// and its draft leaves the server; the draft stays on disk until the
// message is sent, to open again if the user takes it back.
func (a *App) send(cm *composer, at time.Time) { a.sendAs(cm, sending{at: at}) }

// canSendArchive tells whether a composer offers 发送并归档: a reply in a
// thread, with the setting on.
func (a *App) canSendArchive(cm *composer) bool {
	return a.settings.SendArchive && cm.thread != 0 && cm.home != ""
}

// sendAs sends a composer's message as p says, asking first what checks
// find that the user has not answered.
func (a *App) sendAs(cm *composer, p sending) {
	at := p.at
	if cm.quoting.Peek() || cm.fetching.Peek() > 0 || cm.queuing.Peek() {
		return
	}
	acc, ok := a.account(cm.account)
	if !ok {
		cm.err.Set(locales.ComposeAccountRemoved())
		return
	}
	// An address typed and not yet made a chip goes too, as Gmail sends it;
	// what is not an address stops the send.
	for i, list := range []*ui.Signal[[]string]{cm.to, cm.cc, cm.bcc} {
		q := strings.TrimSpace(cm.queries[i].Peek())
		if q == "" {
			continue
		}
		if _, err := parseToken(q); err != nil {
			cm.err.Set(err.Error())
			return
		}
		list.Set(append(slices.Clone(list.Peek()), q))
		cm.queries[i].Set("")
	}
	id := acc.Identity(cm.from)
	m, err := a.messageOf(cm, id.Name, id.Email)
	if err == nil && len(m.Recipients()) == 0 {
		err = errors.New(locales.ComposeNoRecipients())
	}
	if err != nil {
		cm.err.Set(err.Error())
		return
	}
	if c, mention := cm.checks(); c&^p.passed != 0 {
		c &^= p.passed
		p.mention = mention
		cm.pending = p
		cm.asking.Set(c & -c)
		return
	}
	scheduled := !at.IsZero()
	var undo time.Duration
	if !scheduled {
		undo = a.undoSend()
	}
	item := mailout.Item{Account: acc.ID, From: id.Email, Rcpt: m.Recipients(), Subject: m.Subject, Answers: cm.answers,
		Due: at, MessageID: cm.messageID}
	cm.queuing.Set(true)
	cm.err.Set("")
	queued := a.sent(cm, scheduled, p.archive)
	saved := make(chan struct{})
	a.saveLocal(cm, false, saved)
	go func() {
		<-saved
		a.post(func() { a.queue(item, m, undo, queued) })
	}()
}

// sent ends a send of a composer, once its message is in the outbox or
// failed to get there.
func (a *App) sent(cm *composer, scheduled, archive bool) func(mailout.Item, error) {
	return func(it mailout.Item, err error) {
		cm.queuing.Set(false)
		if err != nil {
			cm.err.Set(locales.ComposeCouldNotQueue(err.Error()))
			if cm.win == nil && a.inline.Peek() != cm {
				a.fail(func() string { return locales.ComposeCouldNotQueue(err.Error()) })
			}
			return
		}
		cm.sent = true
		a.unsent[it.ID] = cm
		a.remindLater(cm, it.Account, it.Subject, it.Due)
		a.dropServerDraft(cm)
		a.closeComposer(cm)
		if archive {
			a.archiveReplied(cm, it.Due)
		}
		timeout, now, undo := time.Until(it.Due), time.Now(), true
		switch {
		case scheduled:
			timeout = 8 * time.Second
		case timeout > 0:
			a.undoing.Add(it.ID)
		default:
			// Due already: the message may be on its way.
			timeout, undo = 0, false
		}
		a.toast(func() ui.Toast {
			title := locales.ComposeSent()
			if archive {
				title = locales.ComposeSentArchived()
			}
			if scheduled {
				title = locales.ComposeScheduled(scheduleText(it.Due, now))
			}
			t := ui.Toast{ID: "sending", Title: title, Timeout: timeout}
			if undo {
				t.Action, t.OnAction, t.OnClose = locales.Undo(), func() { a.unsend(it.ID) }, func() { a.undoing.Delete(it.ID) }
			}
			return t
		})
	}
}

// queue builds a message and puts it in the outbox for the sender, then
// calls done on the main thread with the item it made. With undo above
// zero the message waits that long in the outbox, counted from when it
// is there, so building a large message takes nothing from the user's
// time to take it back.
func (a *App) queue(item mailout.Item, m mailout.Message, undo time.Duration, done func(mailout.Item, error)) {
	go func() {
		raw, id, err := mailout.Build(m, false)
		var kept []byte
		if err == nil {
			m.MessageID = id
			kept, _, err = mailout.Build(m, true)
		}
		if err == nil {
			item, err = a.outbox.Add(item, raw, kept, undo)
		}
		a.post(func() {
			if err != nil {
				log.Printf("send: %v", err)
			} else {
				a.loadOutbox()
				a.kickSender()
			}
			done(item, err)
		})
	}()
}

// scheduleText says when a message goes: today's, tomorrow's or another
// day's time.
func scheduleText(t, now time.Time) string {
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch day := t.Sub(today); {
	case day >= 0 && day < 24*time.Hour:
		return locales.ScheduleToday(formatDate(t, "jm"))
	case day >= 24*time.Hour && day < 48*time.Hour:
		return locales.ScheduleTomorrow(formatDate(t, "jm"))
	case t.Year() == now.Year():
		return formatDate(t, "MMMEdjm")
	}
	return formatDate(t, "yMMMdjm")
}

// laterTimes are the times the send button's menu offers: tomorrow
// morning and afternoon, and next Monday morning.
func laterTimes(now time.Time) []time.Time {
	y, m, d := now.Date()
	at := func(days, hour int) time.Time { return time.Date(y, m, d+days, hour, 0, 0, 0, now.Location()) }
	monday := (8 - int(now.Weekday())) % 7
	if monday == 0 {
		monday = 7
	}
	return []time.Time{at(1, 8), at(1, 13), at(monday, 8)}
}
