package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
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
	to, cc, bcc []string
	queries     [3]string // what each address field is typing
	active      int       // the field typed in last
	typedAt     time.Time
	asked       string
	found       []string // suggestions for what is typed
	showCc      bool
	showBcc     bool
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
	fetching    int  // attachments being read or fetched
	queuing     bool // the message is being put in the outbox
	err         string
	win         *mygo.Window
	first, body ui.Handle // the field the composer starts in, and the editor
	bar         formatBar
	sig         string // the signature at the end of the text, as put there

	messageID   string // the draft's and then the message's, without angle brackets
	seen        string // the state of the composer last looked at
	changedAt   time.Time
	localDirty  bool // changed since the draft was last written to disk
	serverDirty bool // changed since it was last put on the server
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
	if a, err := mail.ParseAddress(s); err == nil {
		return a, nil
	}
	if strings.Count(s, "@") == 1 && !strings.ContainsAny(s, " <>,;") {
		return &mail.Address{Address: s}, nil
	}
	return nil, fmt.Errorf("“%s”不是邮件地址。", s)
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
// acc's.
func startFrom(acc config.Account, m store.Message, kind replyKind) *composer {
	cm := newComposer(acc.ID)
	own := strings.ToLower(acc.Email)
	mine := strings.EqualFold(m.From.Addr, own)
	if kind == forward {
		cm.subject = mailout.ForwardSubject(m.Subject)
		cm.quote = mailout.Quote{Forward: true, Intro: "---------- 转发的邮件 ----------\n发件人：" + addressToken(m.From) +
			"\n日期：" + longDate(m.Date) + "\n主题：" + m.Subject + "\n收件人：" + addressList(m.Recipients.To)}
		return cm
	}
	cm.subject = mailout.ReplySubject(m.Subject)
	cm.inReplyTo = m.MessageID
	cm.refs = append(slices.Clone(m.References), m.MessageID)
	if m.MessageID == "" {
		cm.refs = slices.Clone(m.References)
	}
	cm.answers = m.ID
	seen := map[string]bool{own: true}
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
		seen[own] = false
		add(&cm.to, m.Recipients.To)
	case len(m.Recipients.ReplyTo) > 0:
		add(&cm.to, m.Recipients.ReplyTo)
	default:
		add(&cm.to, []store.Address{m.From})
	}
	if kind == replyAll {
		seen[own] = true
		add(&cm.cc, m.Recipients.To)
		add(&cm.cc, m.Recipients.Cc)
		cm.showCc = len(cm.cc) > 0
	}
	cm.quote = mailout.Quote{Intro: longDate(m.Date) + "，" + addressToken(m.From) + " 写道："}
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
	if len(r.msgs) == 0 {
		return
	}
	m := r.msgs[len(r.msgs)-1]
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
			}
		}
		var inline []mailout.Inline
		var imgErr error
		if err == nil && ok {
			inline, imgErr = a.quotedImages(ctx, e, m, b.HTML)
		}
		a.update(func() {
			if err != nil || !ok {
				cm.quoting = false
				cm.err = "原文没能载入，发出的信里不会带上它。"
				return
			}
			cm.withBody(b)
			cm.quote.Inline = inline
			if imgErr != nil {
				cm.err = "原文的图片没能全部载入：" + errorText(imgErr)
			}
		})
	}()
	if kind == forward && e != nil {
		for _, p := range m.Structure.Attachments {
			cm.fetching++
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
				data, err := e.FetchPart(ctx, m, p)
				cancel()
				a.update(func() {
					cm.fetching--
					if err != nil {
						cm.err = "附件“" + p.Name + "”没能载入：" + errorText(err)
						return
					}
					cm.files = append(cm.files, attachment{p.Name, p.Type, data})
				})
			}()
		}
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
	title := cm.subject
	if title == "" {
		title = "写邮件"
	}
	cm.win = mygo.NewWindow(kitWindow(mygo.WindowOptions{
		Title: title, Width: 760, Height: 680, MinWidth: 480, MinHeight: 420,
		Content: ui.View(func(c *ui.Context) {
			kit.Apply(c)
			ui.Column(c).Fill().Padding(kit.Top(c), kit.PageSide, kit.PageSide).Children(func() {
				a.composerView(c, cm)
			})
		}),
	}))
	cm.win.OnClosed(func() {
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
	root.OnShortcut(ui.Cmd, ui.KeyEnter, func() { a.send(cm) })
	a.autosave(c, cm)
	if files := root.DroppedFiles(); len(files) > 0 {
		a.insertFiles(cm, files)
	}
	root.Children(func() {
		if len(a.accounts.List) > 1 {
			labels := make([]string, len(a.accounts.List))
			chosen := 0
			for i, acc := range a.accounts.List {
				labels[i] = acc.Label()
				if acc.ID == cm.account {
					chosen = i
				}
			}
			from := labels[chosen]
			ui.Field(c, "发件人", func() {
				if ui.Select(c.Key("from"), &from, labels).Changed() {
					cm.account = a.accounts.List[slices.Index(labels, from)].ID
					a.resign(cm)
				}
			})
		}
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			a.addressField(c, cm, 0, "收件人", &cm.to).Grow(1).Bind(&cm.first)
			if !cm.showCc && ui.Button(c.Key("show-cc"), "抄送").Clicked() {
				cm.showCc = true
			}
			if !cm.showBcc && ui.Button(c.Key("show-bcc"), "密送").Clicked() {
				cm.showBcc = true
			}
		})
		if cm.showCc {
			a.addressField(c, cm, 1, "抄送", &cm.cc)
		}
		if cm.showBcc {
			a.addressField(c, cm, 2, "密送", &cm.bcc)
		}
		ui.TextInput(c.Key("subject"), &cm.subject).Placeholder("主题").Label("主题").FillWidth()
		formatToolbar(c, cm.doc, &cm.bar, &cm.body, func() { a.pickImages(cm) })
		svc := c.Services()
		frame := editorFrame(c).FillWidth()
		if inline {
			frame.Height(240)
		} else {
			frame.Grow(1).MinHeight(160)
		}
		frame.Children(func() {
			richtext.Editor(c.Key("body"), cm.doc, richtext.EditorOptions{
				Label: "正文", Placeholder: "写点什么…",
				OnLinkCommand: func() { cm.bar.openLink(cm.doc) },
				OnKey: func(key ui.Key, mods ui.Modifiers) bool {
					return key == ui.KeyV && mods == ui.Cmd && a.pasteInto(cm, svc)
				},
				OnCommand: func(name string) bool { return name == "paste" && a.pasteInto(cm, svc) },
			}).Fill().Bind(&cm.body)
		})
		a.quoteView(c, cm)
		if len(cm.files) > 0 || cm.fetching > 0 {
			ui.Row(c).Wrap().Gap(8).Children(func() {
				for i, f := range cm.files {
					ui.Row(c.Key(fmt.Sprint("file", i))).Gap(6).AlignItems(ui.Center).Padding(4, 6, 4, 10).Radius(t.Radius).Border(1, t.Border).Children(func() {
						ui.Icon(c, iconPaperclip).Size(14, 14).TextColor(t.TextMuted)
						ui.Text(c, f.name).SingleLine().MaxWidth(220)
						kit.Muted(c, size(uint32(len(f.data))))
						if kit.IconButton(c, "remove", iconClose, "移除 "+f.name, "").Clicked() {
							cm.files = slices.Delete(slices.Clone(cm.files), i, i+1)
						}
					})
				}
				if cm.fetching > 0 {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c)
						kit.Muted(c, "正在载入附件")
					})
				}
			})
		}
		if cm.err != "" {
			ui.Text(c, cm.err).TextColor(t.Danger).Selectable()
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			send := ui.PrimaryButton(c.Key("send"), "发送").Disabled(cm.quoting || cm.fetching > 0 || cm.queuing).Tooltip("Ctrl+Enter")
			if send.Clicked() {
				a.send(cm)
			}
			if kit.IconButton(c, "attach", iconPaperclip, "添加附件", "添加附件").Clicked() {
				a.pickFiles(cm)
			}
			ui.Spacer(c)
			if inline && kit.IconButton(c, "pop-out", iconPopOut, "在新窗口中写", "在新窗口中写").Clicked() {
				a.openComposer(cm)
			}
			if kit.IconButton(c, "discard", iconTrash, "放弃", "放弃这封信").Clicked() {
				a.discard(cm)
			}
		})
	})
}

// addressField is a field of addresses, which suggests those the account
// knows as they are typed.
func (a *App) addressField(c *ui.Context, cm *composer, i int, label string, list *[]string) ui.Element {
	suggestions := cm.found
	if cm.active != i {
		suggestions = nil
	}
	f := ui.TokenField(c.Key(fmt.Sprint("addr", i)), list, suggestions).Label(label).Placeholder(label).Query(&cm.queries[i])
	if f.Changed() {
		cm.active, cm.typedAt = i, time.Now()
	}
	q := cm.queries[cm.active]
	if i == 2 || (i == 0 && !cm.showBcc && !cm.showCc) || (i == 1 && !cm.showBcc) {
		// The last field asks once for all of them.
		a.lookUp(c, cm, q)
	}
	return f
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
			kit.Muted(c, "正在载入原文")
		})
		return
	}
	label := "显示原文"
	if cm.quote.Forward {
		label = "显示转发的邮件"
	}
	if cm.showQuote {
		label = "隐藏原文"
	}
	if ui.Button(c.Key("quote"), label).AlignSelf(ui.Start).Clicked() {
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
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: parent, Title: "添加附件", Multiple: true})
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
				err = errors.New("文件夹不能作附件")
			}
			if err == nil && total+int(fi.Size()) > maxAttachments {
				err = errors.New("附件和图片加起来超过 25 MB，服务器多半不收")
			}
			var data []byte
			if err == nil {
				data, err = os.ReadFile(p)
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("%s：%w", filepath.Base(p), err))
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

// send puts a composer's message in the outbox, then closes the composer
// and drops its draft: until the outbox has the message, they are all
// there is of it.
func (a *App) send(cm *composer) {
	if cm.quoting || cm.fetching > 0 || cm.queuing {
		return
	}
	acc, ok := a.account(cm.account)
	if !ok {
		cm.err = "这个账户已经移除了。"
		return
	}
	m, err := a.messageOf(cm, acc.Name, acc.Email)
	if err == nil && len(m.Recipients()) == 0 {
		err = errors.New("还没有收件人。")
	}
	if err != nil {
		cm.err = err.Error()
		return
	}
	item := mailout.Item{Account: acc.ID, From: acc.Email, Rcpt: m.Recipients(), Subject: m.Subject, Answers: cm.answers}
	cm.queuing, cm.err = true, ""
	a.queue(item, m, func(err error) {
		cm.queuing = false
		if err != nil {
			cm.err = "邮件没能放进发件箱：" + err.Error()
			if cm.win == nil && a.inline != cm {
				a.notice = cm.err
			}
			return
		}
		cm.sent = true
		a.dropDraft(cm)
		a.closeComposer(cm)
	})
}

// queue builds a message and puts it in the outbox for the sender, then
// calls done on the main thread.
func (a *App) queue(item mailout.Item, m mailout.Message, done func(error)) {
	go func() {
		raw, id, err := mailout.Build(m, false)
		var kept []byte
		if err == nil {
			m.MessageID = id
			kept, _, err = mailout.Build(m, true)
		}
		if err == nil {
			_, err = a.outbox.Add(item, raw, kept)
		}
		a.update(func() {
			if err != nil {
				log.Printf("send: %v", err)
			} else {
				a.toasts = append(a.toasts, ui.Toast{ID: "sending", Title: "正在发送…"})
				a.loadOutbox()
				a.kickSender()
			}
			done(err)
		})
	}()
}

func toastSent(it mailout.Item) ui.Toast {
	return ui.Toast{ID: "sending", Title: "邮件已发出", Type: "success"}
}
