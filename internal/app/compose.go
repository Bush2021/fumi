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

// composer is a message being written, in a window of its own or below the
// thread it replies in.
type composer struct {
	account     string
	from        string // the address it is sent from, the account's own when empty
	to, cc, bcc []string
	queries     [3]string // what each address field is typing
	active      int       // the field typed in last
	typedAt     time.Time
	asked       string
	found       []string // suggestions for what is typed
	foundFor    string   // the query found answers, behind asked while it is looked up
	showCc      bool
	showBcc     bool
	// expanded shows the fields of a reply below its thread, which
	// otherwise says on one line whom it goes to; showFormat shows its
	// formatting toolbar.
	expanded    bool
	showFormat  bool
	subject     string
	doc         *richtext.Document
	quote       mailout.Quote
	quoting     bool // the quote's body is being fetched
	showQuote   bool
	inReplyTo   string
	refs        []string
	answers     int64
	thread      int64 // the thread it replies in, below which it shows
	files       []attachment
	fetching    int       // attachments being read or fetched
	queuing     bool      // the message is being put in the outbox
	scheduling  bool      // the dialog choosing when to send shows
	when        time.Time // the time it chooses
	err         string
	win         *mygo.Window
	first, body ui.Handle    // the field the composer starts in, and the editor
	fields      [3]ui.Handle // the Cc and Bcc fields; To is first
	focused     [3]bool      // the address fields that had the focus
	tokens      [3]int       // how many addresses each field held
	bar         formatBar
	sig         string // the signature at the end of the text, as put there
	// naming shows the dialog that names a template.
	naming                    bool
	templateName, templateErr string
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

func newComposer(account string) *composer {
	return &composer{account: account, doc: richtext.NewDocument(richtext.NewText(""))}
}

// empty tells a composer with nothing the user put in it.
func (cm *composer) empty() bool {
	body := strings.TrimSuffix(cm.doc.Text().String(), cm.sig)
	return len(cm.to)+len(cm.cc)+len(cm.bcc) == 0 && strings.TrimSpace(body) == "" && len(cm.files) == 0
}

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
	// and "Kaede (work)" are not names to a parser of headers.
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
	cm := newComposer(acc.ID)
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
		cm.subject = mailout.ForwardSubject(m.Subject)
		cm.quote = mailout.Quote{Forward: true,
			Intro: locales.ComposeForwardIntro(addressToken(m.From), longDate(m.Date), m.Subject, addressList(m.Recipients.To))}
		return cm
	}
	cm.subject = mailout.ReplySubject(m.Subject)
	cm.inReplyTo = m.MessageID
	cm.refs = store.MessageIDs(m.References)
	if m.MessageID != "" {
		cm.refs = append(cm.refs, m.MessageID)
	}
	cm.answers = m.ID
	seen := maps.Clone(own)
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
		add(&cm.to, m.Recipients.To)
	case len(m.Recipients.ReplyTo) > 0:
		add(&cm.to, m.Recipients.ReplyTo)
	default:
		add(&cm.to, []store.Address{m.From})
	}
	if kind == replyAll {
		seen[cm.from] = true
		// Those it went to stay in To, as Gmail and Outlook keep them.
		if !mine {
			add(&cm.to, m.Recipients.To)
		}
		add(&cm.cc, m.Recipients.Cc)
		cm.showCc = len(cm.cc) > 0
	}
	cm.quote = mailout.Quote{Intro: locales.ComposeReplyIntro(longDate(m.Date), addressToken(m.From))}
	return cm
}

// withBody gives a composer's quote the body of the message it quotes.
func (cm *composer) withBody(b store.Body) {
	cm.quote.HTML = b.HTML
	cm.quote.Text = b.Text
	if cm.quote.Text == "" {
		cm.quote.Text = mailmime.HTMLText(b.HTML)
	}
	cm.quoting = false
}

// compose opens a window to write a new message from the account the list
// shows, or that of the thread open.
func (a *App) compose() {
	account := a.list.account
	if account == "" && len(a.reader.msgs) > 0 {
		account = a.reader.msgs[0].Account
	}
	if account == "" && len(a.accounts.List) > 0 {
		account = a.accounts.List[0].ID
	}
	if account == "" {
		return
	}
	cm := newComposer(account)
	a.sign(cm)
	cm.first.Focus()
	a.openComposer(cm)
}

// reply starts a reply to, or a forward of, the latest message of the
// thread the reader shows, below it.
func (a *App) reply(kind replyKind) {
	r := &a.reader
	i := len(r.msgs) - 1
	for i >= 0 && a.isDraft(r.msgs[i]) {
		i--
	}
	if i < 0 {
		return
	}
	m := r.msgs[i]
	acc, ok := a.account(m.Account)
	if !ok {
		return
	}
	if old := a.inline; old != nil && !old.empty() {
		// What was being written keeps on in a window.
		a.openComposer(old)
	}
	cm := startFrom(acc, m, kind)
	a.sign(cm)
	cm.thread = r.thread
	cm.quoting = true
	if kind == forward {
		cm.expanded = true
		cm.first.Focus()
	} else {
		cm.body.Focus()
	}
	a.inline = cm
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
		a.update(func() {
			if kind == forward && e != nil {
				a.forwardAttachments(cm, e, m)
			}
			if err != nil || !ok {
				cm.quoting = false
				cm.err = locales.ComposeQuoteNotLoaded()
				return
			}
			cm.withBody(b)
			cm.quote.Inline = inline
			if imgErr != nil {
				cm.err = locales.ComposeQuoteImagesNotLoaded(errorText(imgErr))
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
		cm.fetching++
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			data, err := e.FetchPart(ctx, m, p)
			cancel()
			a.update(func() {
				cm.fetching--
				if err != nil {
					cm.err = locales.ComposeAttachmentNotLoaded(p.Name, errorText(err))
					return
				}
				cm.files = append(cm.files, attachment{p.Name, p.Type, data})
			})
		}()
	}
}

// replyApart starts a reply or a forward in a window of its own.
func (a *App) replyApart(kind replyKind) {
	a.reply(kind)
	if cm := a.inline; cm != nil && cm.thread == a.reader.thread {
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
	if a.reader.thread == thread && a.reader.loaded {
		a.reply(kind)
		return
	}
	if i := slices.Index(a.list.threads, thread); i >= 0 {
		a.replyNext = pendingReply{thread, kind}
		a.list.choose(i)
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
	if a.inline == cm {
		a.inline = nil
	}
	if cm.win != nil {
		cm.win.Focus()
		return
	}
	title := func() string {
		if cm.subject == "" {
			return locales.ComposeNewMessage()
		}
		return cm.subject
	}
	cm.win = mygo.NewWindow(kitWindow(mygo.WindowOptions{
		Title: title(), Width: 760, Height: 680, MinWidth: 480, MinHeight: 420,
		Content: ui.View(func(c *ui.Context) {
			kit.Apply(c)
			ui.Column(c).Fill().Padding(kit.Top(c), kit.PageSide, kit.PageSide).Children(func() {
				a.composerView(c, cm)
			})
			// Escape keeps the draft and closes, as Gmail's; a menu or a
			// dialog open takes it first.
			if c.Shortcut(0, ui.KeyEscape) && cm.win != nil {
				cm.win.Close()
			}
		}),
	}))
	relabel := mygo.App.OnLocaleChanged(func(string) { cm.win.SetTitle(title()) })
	cm.win.OnClosed(func() {
		relabel()
		cm.win = nil
		a.composers = slices.DeleteFunc(a.composers, func(x *composer) bool { return x == cm })
		a.keepDraft(cm)
	})
	a.composers = append(a.composers, cm)
	cm.win.Show()
}

// discard gives a composer up, and its draft with it.
func (a *App) discard(cm *composer) {
	a.dropDraft(cm)
	a.closeComposer(cm)
}

// closeComposer ends a composer, sent or given up.
func (a *App) closeComposer(cm *composer) {
	if a.inline == cm {
		a.inline = nil
	}
	if cm.win != nil {
		cm.win.Close()
	}
}

func (a *App) composerView(c *ui.Context, cm *composer) {
	t := c.Theme()
	inline := cm.win == nil
	root := ui.Column(c.Key("composer")).FillWidth().Gap(10)
	if !inline {
		root.Grow(1)
	} else {
		root.Padding(12).Radius(kit.PanelRadius).Border(1, t.Border)
	}
	root.OnShortcut(ui.Cmd, ui.KeyEnter, func() { a.send(cm, time.Time{}) })
	a.autosave(c, cm)
	if files := root.DroppedFiles(); len(files) > 0 {
		a.insertFiles(cm, files)
	}
	a.scheduleDialog(c, cm)
	a.templateDialog(c, cm)
	root.Children(func() {
		type sender struct {
			account string
			config.Identity
		}
		var senders []sender
		var labels []string
		from := ""
		for _, acc := range a.accounts.List {
			for _, id := range acc.Identities() {
				label := addressToken(store.Address{Name: id.Name, Addr: id.Email})
				senders, labels = append(senders, sender{acc.ID, id}), append(labels, label)
				if acc.ID == cm.account && (from == "" || strings.EqualFold(id.Email, cm.from)) {
					from = label
				}
			}
		}
		if inline && !cm.expanded && len(cm.to)+len(cm.cc)+len(cm.bcc) > 0 && badAddress(cm) == "" {
			a.recipientLine(c, cm)
		} else {
			if len(senders) > 1 {
				headerRow(c, locales.From(), func() {
					kit.Select(c.Key("from"), &from, labels, func() {
						s := senders[slices.Index(labels, from)]
						changed := s.account != cm.account
						cm.account, cm.from = s.account, strings.ToLower(s.Email)
						if changed {
							a.resign(cm)
						}
					}).Grow(1)
				})
			}
			headerRow(c, locales.To(), func() {
				a.addressField(c, cm, 0, locales.To(), &cm.to).Grow(1)
				if !cm.showCc && textButton(c, "show-cc", locales.Cc()).Clicked() {
					cm.showCc = true
				}
				if !cm.showBcc && textButton(c, "show-bcc", locales.Bcc()).Clicked() {
					cm.showBcc = true
				}
			})
			if cm.showCc {
				headerRow(c, locales.Cc(), func() { a.addressField(c, cm, 1, locales.Cc(), &cm.cc).Grow(1) })
			}
			if cm.showBcc {
				headerRow(c, locales.Bcc(), func() { a.addressField(c, cm, 2, locales.Bcc(), &cm.bcc).Grow(1) })
			}
			if bad := badAddress(cm); bad != "" {
				ui.Text(c, bad).TextColor(t.Danger).Selectable().PaddingStart(56)
			}
			headerRow(c, locales.Subject(), func() { ui.TextInput(c.Key("subject"), &cm.subject).Label(locales.Subject()).Grow(1) })
		}
		// Ctrl+K opens the link popover of the toolbar, which shows for it.
		if !inline || cm.showFormat || cm.bar.linkOpen {
			formatToolbar(c, cm.doc, &cm.bar, &cm.body, func() { a.pickImages(cm) })
		}
		svc := c.Services()
		body := richtext.Editor(c.Key("body"), cm.doc, richtext.EditorOptions{
			Label: locales.ComposeBody(), Placeholder: locales.ComposeBodyPlaceholder(),
			OnLinkCommand: func() { cm.bar.openLink(cm.doc) },
			OnKey: func(key ui.Key, mods ui.Modifiers) bool {
				return key == ui.KeyV && mods == ui.Cmd && a.pasteInto(cm, svc)
			},
			OnCommand: func(name string) bool { return name == "paste" && a.pasteInto(cm, svc) },
		}).FillWidth()
		if inline {
			body.Height(240)
		} else {
			body.Grow(1).MinHeight(160)
		}
		body.Bind(&cm.body)
		a.quoteView(c, cm)
		if len(cm.files) > 0 || cm.fetching > 0 {
			ui.Row(c).Wrap().Gap(8).Children(func() {
				for i, f := range cm.files {
					ui.Row(c.Key(fmt.Sprint("file", i))).Gap(6).AlignItems(ui.Center).Padding(4, 6, 4, 10).Radius(t.Radius).Border(1, t.Border).Children(func() {
						ui.Icon(c, iconPaperclip).Size(14, 14).TextColor(t.TextMuted)
						ui.Text(c, f.name).SingleLine().MaxWidth(220)
						kit.Muted(c, size(uint32(len(f.data))))
						if kit.IconButton(c, "remove", iconClose, locales.ComposeRemoveFile(f.name), "").Clicked() {
							cm.files = slices.Delete(slices.Clone(cm.files), i, i+1)
						}
					})
				}
				if cm.fetching > 0 {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c)
						kit.Muted(c, locales.ComposeLoadingAttachments())
					})
				}
			})
		}
		if cm.err != "" {
			ui.Text(c, cm.err).TextColor(t.Danger).Selectable()
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			busy := cm.quoting || cm.fetching > 0 || cm.queuing
			send := ui.PrimarySplitButton(c.Key("send"), locales.ComposeSend())
			send.Button.Disabled(busy).Tooltip(ui.ShortcutText(ui.Cmd, ui.KeyEnter))
			send.Arrow.Label(locales.ComposeScheduleSend()).Disabled(busy).Menu(func(m *ui.Menu) {
				now := time.Now()
				for _, t := range laterTimes(now) {
					if m.Item(scheduleText(t, now)).Chosen() {
						a.send(cm, t)
					}
				}
				m.Separator()
				if m.Item(locales.PickDateTime()).Chosen() {
					cm.when = laterTimes(now)[0]
					cm.scheduling = true
				}
			})
			if send.Button.Clicked() {
				a.send(cm, time.Time{})
			}
			if kit.IconButton(c, "attach", iconPaperclip, locales.ComposeAttachFiles(), locales.ComposeAttachFiles()).Clicked() {
				a.pickFiles(cm)
			}
			if inline && kit.IconButton(c, "format", iconFormat, locales.ComposeFormatting(), "").Clicked() {
				cm.showFormat = !cm.showFormat
			}
			a.templateButton(c, cm)
			ui.Spacer(c)
			if inline && kit.IconButton(c, "pop-out", iconPopOut, locales.ComposePopOut(), locales.ComposePopOut()).Clicked() {
				a.openComposer(cm)
			}
			if kit.IconButton(c, "discard", iconTrash, locales.ComposeDiscard(), locales.ComposeDiscardDraft()).Clicked() {
				a.discard(cm)
			}
		})
	})
}

// scheduleDialog chooses the day and the time to send a message at.
func (a *App) scheduleDialog(c *ui.Context, cm *composer) {
	if !cm.scheduling {
		return
	}
	t := c.Theme()
	ui.Modal(c, &cm.scheduling, func() {
		ui.Column(c).Width(360).Gap(16).Children(func() {
			ui.Text(c, locales.ComposeScheduleSend()).FontSize(20).FontWeight(600)
			ui.Row(c).Gap(12).Children(func() {
				ui.Field(c, locales.Date(), func() { ui.DateInput(c.Key("day"), &cm.when).Label(locales.Date()) }).Grow(1)
				ui.Field(c, locales.Time(), func() { ui.TimeInput(c.Key("time"), &cm.when).Label(locales.Time()) })
			})
			past := !cm.when.After(time.Now())
			if past {
				ui.Text(c, locales.ComposeTimePassed()).TextColor(t.Danger)
			} else {
				note := locales.ComposeScheduleNoteTray()
				if runtime.GOOS == "darwin" {
					note = locales.ComposeScheduleNoteMenuBar()
				}
				kit.Muted(c, note)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if kit.Button(c, locales.Cancel()).Clicked() {
					cm.scheduling = false
				}
				if ui.PrimaryButton(c, locales.ComposeScheduleSend()).Disabled(past).Clicked() {
					cm.scheduling = false
					a.send(cm, cm.when)
				}
			})
		})
	})
}

// recipientLine says on one line whom a reply below its thread goes to;
// a click shows its fields, the subject's too.
func (a *App) recipientLine(c *ui.Context, cm *composer) {
	t := c.Theme()
	line := ui.Row(c.Key("recipients")).Gap(8).AlignItems(ui.Center).MinHeight(34).Padding(0, 8).Radius(t.Radius).
		Cursor(ui.CursorPointer).Focusable().Label(locales.ComposeRecipientsAndSubject())
	if line.Hovered() {
		line.Background(t.SurfaceHover)
	}
	line.Children(func() {
		kit.Muted(c, locales.ComposeSendTo()).Shrink(0)
		ui.Text(c, recipientSummary(slices.Concat(cm.to, cm.cc, cm.bcc))).SingleLine().MinWidth(0)
	})
	if line.Clicked() || line.Shortcut(0, ui.KeyEnter) {
		cm.expanded = true
		cm.first.Focus()
	}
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
func headerRow(c *ui.Context, label string, field func()) {
	ui.Row(c.Key("row-" + label)).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Row(c).Width(48).Height(34).AlignItems(ui.Center).Children(func() { kit.Muted(c, label) })
		field()
	})
}

// textButton is a button of muted text with no face until the pointer is
// over it, for actions beside a field.
func textButton(c *ui.Context, key, label string) ui.Element {
	t := c.Theme()
	b := kit.Button(c.Key(key), label).Padding(7, 8).Background(ui.Transparent).Border(1, ui.Transparent).TextColor(t.TextMuted)
	if b.Hovered() {
		b.Background(t.SurfaceHover).TextColor(t.Text)
	}
	return b
}

// addressField is a field of addresses, which suggests those the account
// knows as they are typed.
func (a *App) addressField(c *ui.Context, cm *composer, i int, label string, list *[]string) ui.Element {
	suggestions := cm.found
	if cm.active != i {
		suggestions = nil
	}
	handle := &cm.fields[i]
	if i == 0 {
		handle = &cm.first
	}
	f := ui.TokenField(c.Key(fmt.Sprint("addr", i)), list, suggestions).Label(label).Query(&cm.queries[i]).Bind(handle)
	if f.Changed() {
		cm.active, cm.typedAt = i, time.Now()
		// Enter takes the first suggestion for what was typed, as Gmail's.
		if n := len(*list); n > cm.tokens[i] {
			if last := (*list)[n-1]; cm.foundFor == last && len(cm.found) > 0 {
				if _, err := parseToken(last); err != nil {
					(*list)[n-1] = cm.found[0]
					*list = slices.Compact(*list)
				}
			}
		}
	}
	cm.tokens[i] = len(*list)
	// Leaving the field takes what was typed, as Tab does in Gmail.
	focused := handle.FocusWithin(c)
	if cm.focused[i] && !focused {
		cm.takeTyped(i, list)
	}
	cm.focused[i] = focused
	f.Invalid(slices.ContainsFunc(*list, func(s string) bool { _, err := parseToken(s); return err != nil }))
	q := cm.queries[cm.active]
	if i == 2 || (i == 0 && !cm.showBcc && !cm.showCc) || (i == 1 && !cm.showBcc) {
		// The last field asks once for all of them.
		a.lookUp(c, cm, q)
	}
	return f
}

// takeTyped makes what field i typed an address: the first suggestion
// for it, or itself when it is one.
func (cm *composer) takeTyped(i int, list *[]string) {
	q := strings.TrimSpace(cm.queries[i])
	switch {
	case q == "":
		return
	case cm.foundFor == q && len(cm.found) > 0:
		q = cm.found[0]
	default:
		if _, err := parseToken(q); err != nil {
			return
		}
	}
	if !slices.Contains(*list, q) {
		*list = append(*list, q)
	}
	cm.queries[i] = ""
	cm.tokens[i] = len(*list)
}

// badAddress says the first of a composer's addresses that is not one.
func badAddress(cm *composer) string {
	for _, s := range slices.Concat(cm.to, cm.cc, cm.bcc) {
		if _, err := parseToken(s); err != nil {
			return err.Error()
		}
	}
	return ""
}

// lookUp finds the addresses of what is typed, once typing pauses.
func (a *App) lookUp(c *ui.Context, cm *composer, q string) {
	const pause = 150 * time.Millisecond
	if q == cm.asked {
		return
	}
	if wait := pause - time.Since(cm.typedAt); wait > 0 {
		c.After(wait)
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
		a.update(func() {
			if cm.asked != q {
				return
			}
			cm.foundFor = q
			cm.found = cm.found[:0]
			for _, f := range found {
				cm.found = append(cm.found, addressToken(store.Address{Name: f.Name, Addr: f.Addr}))
			}
			if cm.win != nil {
				cm.win.Invalidate()
			}
		})
	}()
}

// quoteView shows, folded, the message a reply quotes or a forward
// carries, which goes below what the user wrote as it was.
func (a *App) quoteView(c *ui.Context, cm *composer) {
	if cm.quote.Intro == "" {
		return
	}
	t := c.Theme()
	if cm.quoting {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c)
			kit.Muted(c, locales.ComposeLoadingOriginal())
		})
		return
	}
	label := locales.ComposeShowOriginal()
	if cm.quote.Forward {
		label = locales.ComposeShowForwarded()
	}
	if cm.showQuote {
		label = locales.ComposeHideOriginal()
	}
	if kit.Button(c.Key("quote"), label).AlignSelf(ui.Start).Clicked() {
		cm.showQuote = !cm.showQuote
	}
	if cm.showQuote {
		ui.Column(c).BorderWidth(0, 0, 0, 2).BorderColor(t.Border).PaddingStart(12).TextColor(t.TextMuted).Gap(6).Children(func() {
			ui.Text(c, cm.quote.Intro)
			ui.Text(c, strings.TrimSpace(cm.quote.Text)).MaxLines(40)
		})
	}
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
		a.update(func() { a.attachFiles(cm, paths) })
	}()
}

// attachFiles reads files into a composer, refusing what would make it too
// large to send.
func (a *App) attachFiles(cm *composer, paths []string) {
	total := cm.size()
	cm.fetching++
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
		a.update(func() {
			cm.fetching--
			cm.files = append(cm.files, add...)
			if err := errors.Join(errs...); err != nil {
				cm.err = err.Error()
			}
			if cm.win != nil {
				cm.win.Invalidate()
			}
		})
	}()
}

// send puts a composer's message in the outbox, to go at, or once the
// user had a few seconds to take it back with at zero. The composer closes
// and its draft leaves the server; the draft stays on disk until the
// message is sent, to open again if the user takes it back.
func (a *App) send(cm *composer, at time.Time) {
	if cm.quoting || cm.fetching > 0 || cm.queuing {
		return
	}
	acc, ok := a.account(cm.account)
	if !ok {
		cm.err = locales.ComposeAccountRemoved()
		return
	}
	// An address typed and not yet made a chip goes too, as Gmail sends it;
	// what is not an address stops the send.
	for i, list := range []*[]string{&cm.to, &cm.cc, &cm.bcc} {
		q := strings.TrimSpace(cm.queries[i])
		if q == "" {
			continue
		}
		if _, err := parseToken(q); err != nil {
			cm.err = err.Error()
			return
		}
		*list = append(*list, q)
		cm.queries[i] = ""
	}
	id := acc.Identity(cm.from)
	m, err := a.messageOf(cm, id.Name, id.Email)
	if err == nil && len(m.Recipients()) == 0 {
		err = errors.New(locales.ComposeNoRecipients())
	}
	if err != nil {
		cm.err = err.Error()
		return
	}
	scheduled := !at.IsZero()
	if !scheduled {
		at = time.Now().Add(a.undoSend())
	}
	item := mailout.Item{Account: acc.ID, From: id.Email, Rcpt: m.Recipients(), Subject: m.Subject, Answers: cm.answers,
		Due: at, MessageID: cm.messageID}
	cm.queuing, cm.err = true, ""
	queued := a.sent(cm, at, scheduled)
	saved := make(chan struct{})
	a.saveLocal(cm, false, saved)
	go func() {
		<-saved
		a.post(func() { a.queue(item, m, queued) })
	}()
}

// sent ends a send of a composer, once its message is in the outbox or
// failed to get there.
func (a *App) sent(cm *composer, at time.Time, scheduled bool) func(mailout.Item, error) {
	return func(it mailout.Item, err error) {
		cm.queuing = false
		if err != nil {
			cm.err = locales.ComposeCouldNotQueue(err.Error())
			if cm.win == nil && a.inline != cm {
				a.fail(func() string { return locales.ComposeCouldNotQueue(err.Error()) })
			}
			return
		}
		cm.sent = true
		a.unsent[it.ID] = cm
		a.dropServerDraft(cm)
		a.closeComposer(cm)
		timeout, now := a.undoSend(), time.Now()
		if scheduled {
			timeout = 8 * time.Second
		} else {
			a.undoing[it.ID] = true
		}
		a.toasts = append(a.toasts, func() ui.Toast {
			title := locales.ComposeSent()
			if scheduled {
				title = locales.ComposeScheduled(scheduleText(at, now))
			}
			return ui.Toast{ID: "sending", Title: title, Timeout: timeout, Action: locales.Undo(),
				OnAction: func() { a.unsend(it.ID) }, OnClose: func() { delete(a.undoing, it.ID) }}
		})
	}
}

// queue builds a message and puts it in the outbox for the sender, then
// calls done on the main thread with the item it made.
func (a *App) queue(item mailout.Item, m mailout.Message, done func(mailout.Item, error)) {
	go func() {
		raw, id, err := mailout.Build(m, false)
		var kept []byte
		if err == nil {
			m.MessageID = id
			kept, _, err = mailout.Build(m, true)
		}
		if err == nil {
			item, err = a.outbox.Add(item, raw, kept)
		}
		a.update(func() {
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
