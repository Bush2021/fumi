package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"
	"github.com/emersion/go-message/mail"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

const (
	// localSave is how long typing pauses before a draft is kept on disk.
	localSave = time.Second
	// serverSave is how long it pauses before the draft goes to the
	// server's Drafts mailbox, where the user's other clients see it.
	serverSave = 30 * time.Second
)

// draft is what a composer keeps on disk, in the user's data rather than
// the cache, so that a crash or a restart loses nothing.
type draft struct {
	Account     string
	From        string `json:",omitempty"`
	MessageID   string
	To, Cc, Bcc []string
	Subject     string
	Body        richtext.Text
	Quote       mailout.Quote
	InReplyTo   string
	References  []string
	Answers     int64
	Files       []string // names of the files beside it, in order
	Names       []string `json:",omitempty"` // what each was attached as
	Images      []draftImage
	QuoteImages []draftImage // Quote.Inline, kept as files beside it
	Servers     []string     // accounts whose Drafts mailbox got a copy
	Signature   string       // the signature at the end of Body, as put there
	// Pending is a draft newer than its copy on the server, which a
	// restart sends there.
	Pending bool
	// Uploaded is the date of the copy last put on the server.
	Uploaded time.Time
}

// draftWrites lets one draft be written at a time: two saves of the same
// draft would rename their files over each other, which Windows refuses.
// pending counts the writes started, which a test waits for before its
// folder goes.
var draftWrites struct {
	sync.Mutex
	pending sync.WaitGroup
}

// draftImage is a picture of a draft's text, in a file beside it.
type draftImage struct {
	CID, Name, Type, File string
}

// state is what of a composer a save keeps, to tell when it changed.
func (cm *composer) state() string {
	return fmt.Sprint(cm.account, cm.from, cm.to.Peek(), cm.cc.Peek(), cm.bcc.Peek(), cm.subject.Peek(), len(cm.files.Peek()), cm.touched.Peek(), cm.doc.Version())
}

// followedState is state, followed by the binding reading it.
func (cm *composer) followedState() string {
	return fmt.Sprint(cm.account, cm.from, cm.to.Get(), cm.cc.Get(), cm.bcc.Get(), cm.subject.Get(), len(cm.files.Get()), cm.touched.Get(), cm.doc.Version())
}

func (a *App) draftDir(messageID string) string {
	sum := sha256.Sum256([]byte(messageID))
	return filepath.Join(a.draftsDir, hex.EncodeToString(sum[:8]))
}

// autosave keeps a composer's draft once its changes pause: on disk at
// once, on the server after a longer pause.
func (a *App) autosave(cm *composer) {
	c := ui.Current()
	if cm.messageID == "" {
		if acc, ok := a.account(cm.account); ok {
			cm.messageID = mailout.NewMessageID(acc.Email)
		}
	}
	var local, server func()
	stop := func(f *func()) {
		if *f != nil {
			(*f)()
			*f = nil
		}
	}
	// arm waits for the pauses since the last change, which a view made
	// again goes on waiting for.
	arm := func() {
		now := c.Now()
		if cm.localDirty {
			stop(&local)
			local = c.After(max(localSave-now.Sub(cm.changedAt), 0), func() {
				local = nil
				if cm.localDirty {
					cm.localDirty = false
					a.saveLocal(cm, true, nil)
				}
			})
		}
		if cm.serverDirty {
			stop(&server)
			server = c.After(max(serverSave-now.Sub(cm.changedAt), 0), func() {
				server = nil
				if cm.serverDirty {
					a.saveServer(cm)
				}
			})
		}
	}
	ui.OnCleanup(func() {
		stop(&local)
		stop(&server)
	})
	ui.Watch(cm.followedState, func(st, _ string) {
		if st == cm.seen {
			return
		}
		cm.seen, cm.changedAt = st, c.Now()
		if cm.empty() {
			return
		}
		cm.localDirty, cm.serverDirty = true, true
		arm()
	})
	arm()
}

func (a *App) draftOf(cm *composer) draft {
	return draft{Account: cm.account, From: cm.from, MessageID: cm.messageID, To: cm.to.Peek(), Cc: cm.cc.Peek(), Bcc: cm.bcc.Peek(), Subject: cm.subject.Peek(),
		Body: cm.doc.Text(), Quote: cm.quote, InReplyTo: cm.inReplyTo, References: cm.refs, Answers: cm.answers, Signature: cm.sig,
		Servers: cm.onServers, Uploaded: cm.uploaded}
}

// saveLocal writes a composer's draft to disk, its files beside it, and
// calls done, if any, once it is written.
func (a *App) saveLocal(cm *composer, pending bool, done chan<- struct{}) {
	d := a.draftOf(cm)
	d.Pending = pending
	files := cm.files.Peek()
	images := cm.inlineImages()
	quoted := d.Quote.Inline
	d.Quote.Inline = nil
	dir := a.draftDir(cm.messageID)
	draftWrites.pending.Go(func() {
		if done != nil {
			defer close(done)
		}
		draftWrites.Lock()
		defer draftWrites.Unlock()
		err := os.MkdirAll(dir, 0o700)
		for _, f := range files {
			// Named by what it holds: a file replaced by another of the
			// same name must not be taken for the one already written.
			sum := sha256.Sum256(f.data)
			name := hex.EncodeToString(sum[:8]) + "-" + safeName(f.name)
			d.Files, d.Names = append(d.Files, name), append(d.Names, f.name)
			path := filepath.Join(dir, name)
			if _, serr := os.Stat(path); err == nil && serr != nil {
				err = os.WriteFile(path, f.data, 0o600)
			}
		}
		for _, img := range images {
			sum := sha256.Sum256([]byte(img.cid))
			name := "img-" + hex.EncodeToString(sum[:8])
			d.Images = append(d.Images, draftImage{CID: img.cid, Name: img.name, Type: img.typ, File: name})
			path := filepath.Join(dir, name)
			if _, serr := os.Stat(path); err == nil && serr != nil {
				err = os.WriteFile(path, img.data, 0o600)
			}
		}
		for _, in := range quoted {
			sum := sha256.Sum256([]byte(in.ContentID))
			name := "quote-" + hex.EncodeToString(sum[:8])
			d.QuoteImages = append(d.QuoteImages, draftImage{CID: in.ContentID, Name: in.Name, Type: in.Type, File: name})
			path := filepath.Join(dir, name)
			if _, serr := os.Stat(path); err == nil && serr != nil {
				err = os.WriteFile(path, in.Data, 0o600)
			}
		}
		var b []byte
		if err == nil {
			b, err = json.Marshal(d)
		}
		if err == nil {
			tmp := filepath.Join(dir, "draft.json.tmp")
			if err = os.WriteFile(tmp, b, 0o600); err == nil {
				err = os.Rename(tmp, filepath.Join(dir, "draft.json"))
			}
		}
		if err != nil {
			log.Printf("draft: %v", err)
		}
	})
}

// saveServer puts a composer's draft in the Drafts mailbox, in place of
// the copy it put there before.
func (a *App) saveServer(cm *composer) {
	if cm.saving || cm.empty() {
		return
	}
	acc, ok := a.account(cm.account)
	e := a.engine(cm.account)
	if !ok || e == nil {
		return
	}
	id := acc.Identity(cm.from)
	m, err := a.messageOf(cm, id.Name, id.Email)
	if err != nil {
		// Addresses still being typed: the draft waits for them.
		return
	}
	cm.saving, cm.serverDirty = true, false
	m.MessageID = cm.messageID
	account := acc.ID
	state := cm.state()
	date := m.Date
	go func() {
		raw, _, err := mailout.Build(m, true)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err == nil {
			err = e.SaveDraft(ctx, cm.messageID, raw)
		}
		a.post(func() {
			cm.saving = false
			switch {
			case err != nil && !errors.Is(err, backend.ErrNoMailbox):
				log.Printf("draft on the server: %v", err)
				cm.serverDirty = true
			default:
				if err == nil {
					cm.uploaded = date
					if !slices.Contains(cm.onServers, account) {
						cm.onServers = append(cm.onServers, account)
					}
				}
				if cm.state() == state && !cm.sent && !cm.dropped {
					a.saveLocal(cm, false, nil)
				}
			}
		})
	}()
}

// dropDraft forgets a composer's draft, on disk and on the servers, as it
// is sent or given up: also on the accounts it was saved from before the
// user chose another sender.
func (a *App) dropDraft(cm *composer) {
	if cm.messageID == "" {
		return
	}
	dir := a.draftDir(cm.messageID)
	draftWrites.pending.Go(func() {
		draftWrites.Lock()
		defer draftWrites.Unlock()
		if err := os.RemoveAll(dir); err != nil {
			log.Printf("draft: %v", err)
		}
	})
	a.dropServerDraft(cm)
}

// dropServerDraft deletes a composer's draft from the servers it was saved
// to, and stops saving it.
func (a *App) dropServerDraft(cm *composer) {
	if cm.messageID == "" {
		return
	}
	var engines []backend.Engine
	for _, account := range append(slices.Clone(cm.onServers), cm.account) {
		if e := a.engine(account); e != nil && !slices.Contains(engines, e) {
			engines = append(engines, e)
		}
	}
	id := cm.messageID
	cm.localDirty, cm.serverDirty, cm.dropped = false, false, true
	done := make(chan struct{})
	cm.discarding = done
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		for _, e := range engines {
			if err := e.DiscardDraft(ctx, id); err != nil && !errors.Is(err, backend.ErrNoMailbox) {
				log.Printf("draft on the server: %v", err)
			}
		}
	}()
}

// keepDraft saves a composer closed unsent, on disk and on the server,
// when it changed: a draft opened and closed as it was leaves the server's
// copy alone, which another client may have changed since.
func (a *App) keepDraft(cm *composer) {
	if cm.empty() || cm.sent || cm.dropped || cm.messageID == "" || !cm.unsaved() {
		return
	}
	a.saveLocal(cm, true, nil)
	a.saveServer(cm)
}

// unsaved tells a composer with changes not yet saved on the server, or
// on disk.
func (cm *composer) unsaved() bool {
	if s := cm.state(); s != cm.seen {
		cm.seen = s
		cm.localDirty, cm.serverDirty = true, true
	}
	return cm.localDirty || cm.serverDirty
}

// keepDrafts writes the drafts of the composers open to disk, as the app
// quits, waiting for them.
func (a *App) keepDrafts() {
	all := slices.Clone(a.composers.Peek())
	if cm := a.inline.Peek(); cm != nil {
		all = append(all, cm)
	}
	for _, cm := range all {
		if cm.empty() || cm.sent || cm.dropped || cm.messageID == "" || !cm.unsaved() {
			continue
		}
		done := make(chan struct{})
		a.saveLocal(cm, true, done)
		<-done
	}
}

// pushDrafts sends to the server the drafts kept on disk that it lacks, as
// those of a composer open when the app quit.
func (a *App) pushDrafts() {
	go func() {
		dirs, _ := os.ReadDir(a.draftsDir)
		for _, dir := range dirs {
			b, err := os.ReadFile(filepath.Join(a.draftsDir, dir.Name(), "draft.json"))
			if err != nil {
				continue
			}
			var d draft
			if json.Unmarshal(b, &d) != nil || !d.Pending {
				continue
			}
			cm, err := a.loadDraft(store.Message{Account: d.Account, MessageID: d.MessageID})
			if err != nil {
				log.Printf("draft: %v", err)
				continue
			}
			a.post(func() { a.saveServer(cm) })
		}
	}()
}

// messageOf makes the message a composer holds, from an account's name and
// address.
func (a *App) messageOf(cm *composer, name, addr string) (mailout.Message, error) {
	to, err := parseTokens(cm.to.Peek())
	var cc, bcc []*mail.Address
	if err == nil {
		cc, err = parseTokens(cm.cc.Peek())
	}
	if err == nil {
		bcc, err = parseTokens(cm.bcc.Peek())
	}
	if err != nil {
		return mailout.Message{}, err
	}
	text := cm.doc.Text()
	m := mailout.Message{
		From: &mail.Address{Name: name, Address: addr}, To: to, Cc: cc, Bcc: bcc,
		Subject: strings.TrimSpace(cm.subject.Peek()), Text: text.PlainText(),
		HTML:  strings.TrimPrefix(text.HTML(), "<meta charset=\"utf-8\">"),
		Quote: cm.quote, InReplyTo: cm.inReplyTo, References: cm.refs, Date: time.Now(),
		MessageID: cm.messageID,
	}
	for _, f := range cm.files.Peek() {
		m.Attachments = append(m.Attachments, mailout.Attachment{Name: f.name, Type: f.typ, Data: f.data})
	}
	for _, img := range cm.inlineImages() {
		m.Inline = append(m.Inline, mailout.Inline{ContentID: img.cid, Name: img.name, Type: img.typ, Data: img.data})
	}
	return m, nil
}

// editDraft opens a message of the Drafts mailbox in a composer: from what
// Fumi kept of it on disk, or else from the message itself. A draft of a
// reply in thread, the one the reader shows, opens below it.
func (a *App) editDraft(m store.Message, thread int64) {
	for _, cm := range a.composers.Peek() {
		if cm.messageID == m.MessageID {
			cm.win.Focus()
			return
		}
	}
	e := a.engine(m.Account)
	go func() {
		cm, err := a.draftToEdit(e, m)
		a.post(func() {
			if err != nil {
				a.fail(func() string { return locales.DraftsCouldNotOpen(errorText(err)) })
				return
			}
			if !slices.Contains(cm.onServers, m.Account) {
				cm.onServers = append(cm.onServers, m.Account)
			}
			cm.seen = cm.state()
			if thread != 0 {
				if in := a.inline.Peek(); a.reader.thread.Peek() == thread && (in == nil || in.thread != thread) {
					cm.thread = thread
					a.inline.Set(cm)
				}
				return
			}
			cm.focus = focusBody
			a.openComposer(cm)
		})
	}()
}

// draftToEdit makes the composer of a draft of the Drafts mailbox: from
// what Fumi kept of it on disk, unless another client saved it since, or
// else from the message itself.
func (a *App) draftToEdit(e backend.Engine, m store.Message) (*composer, error) {
	cm, err := a.loadDraft(m)
	if err == nil && !changedElsewhere(cm, m) {
		return cm, nil
	}
	fresh, ferr := a.draftFromMessage(e, m)
	if ferr != nil && err == nil {
		// Offline, the copy on disk is better than none.
		return cm, nil
	}
	return fresh, ferr
}

// changedElsewhere tells a draft kept on disk that another client saved
// on the server after Fumi last did. Servers date Fumi's own copy as they
// receive it, up to minutes after Fumi does.
func changedElsewhere(cm *composer, m store.Message) bool {
	return !cm.serverDirty && m.Date.After(cm.uploaded.Add(5*time.Minute))
}

func (a *App) loadDraft(m store.Message) (*composer, error) {
	dir := a.draftDir(m.MessageID)
	b, err := os.ReadFile(filepath.Join(dir, "draft.json"))
	if err != nil {
		return nil, err
	}
	var d draft
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	imgs := map[string]*inlineImage{}
	for _, di := range d.Images {
		data, err := os.ReadFile(filepath.Join(dir, di.File))
		if err != nil {
			return nil, err
		}
		imgs[di.CID] = &inlineImage{cid: di.CID, name: di.Name, typ: di.Type, data: data}
	}
	// The composer's signals are made with what it holds, as this runs
	// off the main thread.
	cm := newComposer(m.Account, withImages(d.Body, imgs))
	cm.messageID, cm.from = d.MessageID, d.From
	cm.to, cm.cc, cm.bcc, cm.subject = addresses(d.To), addresses(d.Cc), addresses(d.Bcc), ui.NewSignal(d.Subject)
	cm.sig = d.Signature
	cm.quote, cm.inReplyTo, cm.refs, cm.answers = d.Quote, d.InReplyTo, d.References, d.Answers
	cm.onServers, cm.uploaded, cm.serverDirty = d.Servers, d.Uploaded, d.Pending
	for _, di := range d.QuoteImages {
		data, err := os.ReadFile(filepath.Join(dir, di.File))
		if err != nil {
			return nil, err
		}
		cm.quote.Inline = append(cm.quote.Inline, mailout.Inline{ContentID: di.CID, Name: di.Name, Type: di.Type, Data: data})
	}
	cm.showCc, cm.showBcc = ui.NewSignal(len(d.Cc) > 0), ui.NewSignal(len(d.Bcc) > 0)
	var files []attachment
	for i, name := range d.Files {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		_, orig, _ := strings.Cut(name, "-")
		if i < len(d.Names) {
			orig = d.Names[i]
		}
		files = append(files, attachment{orig, mailout.TypeOf(orig), data})
	}
	cm.files = ui.NewSignalFunc(files, nil)
	return cm, nil
}

// draftFromMessage makes a composer of a draft another client saved: its
// body, quote and all, becomes what the user edits.
func (a *App) draftFromMessage(e backend.Engine, m store.Message) (*composer, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	b, ok, err := a.store.Body(m.ID)
	if (!ok || err != nil) && e != nil {
		if err = e.FetchBody(ctx, m); err == nil {
			b, ok, err = a.store.Body(m.ID)
			m = a.withParts(m)
		}
	}
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("the draft's body did not come")
	}
	var to, cc, bcc []string
	for _, ad := range m.Recipients.To {
		to = append(to, addressToken(ad))
	}
	for _, ad := range m.Recipients.Cc {
		cc = append(cc, addressToken(ad))
	}
	for _, ad := range m.Recipients.Bcc {
		bcc = append(bcc, addressToken(ad))
	}
	imgs := map[string]*inlineImage{}
	if e != nil {
		for _, p := range m.Structure.Related {
			if p.ContentID == "" || !strings.Contains(b.HTML, "cid:"+p.ContentID) {
				continue
			}
			data, err := e.FetchPart(ctx, m, p)
			if err != nil {
				return nil, err
			}
			imgs[p.ContentID] = &inlineImage{cid: p.ContentID, name: p.Name, typ: p.Type, data: data}
		}
	}
	var files []attachment
	if e != nil {
		for _, p := range m.Structure.Attachments {
			data, err := e.FetchPart(ctx, m, p)
			if err != nil {
				return nil, err
			}
			files = append(files, attachment{p.Name, p.Type, data})
		}
	}
	body := richtext.NewText(strings.TrimRight(b.Text, "\n"))
	if b.HTML != "" {
		body = withImages(richtext.ParseHTML(b.HTML), imgs)
	}
	// The composer's signals are made with what it holds, as this runs
	// off the main thread.
	cm := newComposer(m.Account, body)
	cm.messageID, cm.subject = m.MessageID, ui.NewSignal(m.Subject)
	cm.from = strings.ToLower(m.From.Addr)
	cm.to, cm.cc, cm.bcc = addresses(to), addresses(cc), addresses(bcc)
	cm.showCc, cm.showBcc = ui.NewSignal(len(cc) > 0), ui.NewSignal(len(bcc) > 0)
	cm.inReplyTo, cm.refs = m.InReplyTo, store.MessageIDs(m.References)
	cm.files = ui.NewSignalFunc(files, nil)
	a.endsWithSignature(cm)
	return cm, nil
}

// withImages shows in t, a text just read, the pictures of a draft, which
// it refers to by their Content-IDs.
func withImages(t richtext.Text, imgs map[string]*inlineImage) richtext.Text {
	for _, r := range t.Runs(0, t.Len()) {
		at := r.Attributes.Attachment
		if at == nil {
			continue
		}
		cid, ok := strings.CutPrefix(at.URL, "cid:")
		img := imgs[cid]
		if !ok || img == nil {
			continue
		}
		shown, err := imageAttachment(img)
		if err != nil {
			continue
		}
		// The text was just read, so its attachments are no one else's.
		at.Image, at.Data = shown.Image, img
		if at.Width <= 0 || at.Height <= 0 {
			at.Width, at.Height = shown.Width, shown.Height
		}
	}
	return t
}
