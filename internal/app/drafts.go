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
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-message/mail"

	"github.com/Bush2021/fumi/internal/imapsync"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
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
	MessageID   string
	To, Cc, Bcc []string
	Subject     string
	Body        richtext.Text
	Quote       mailout.Quote
	InReplyTo   string
	References  []string
	Answers     int64
	Files       []string // names of the files beside it, in order
	// Pending is a draft newer than its copy on the server, which a
	// restart sends there.
	Pending bool
}

// state is what of a composer a save keeps, to tell when it changed.
func (cm *composer) state() string {
	return fmt.Sprint(cm.account, cm.to, cm.cc, cm.bcc, cm.subject, len(cm.files), cm.doc.Version())
}

func (a *App) draftDir(messageID string) string {
	sum := sha256.Sum256([]byte(messageID))
	return filepath.Join(a.draftsDir, hex.EncodeToString(sum[:8]))
}

// autosave keeps a composer's draft once its changes pause: on disk at
// once, on the server after a longer pause.
func (a *App) autosave(c *ui.Context, cm *composer) {
	if cm.messageID == "" {
		if acc, ok := a.account(cm.account); ok {
			cm.messageID = mailout.NewMessageID(acc.Email)
		}
	}
	now := c.Now()
	if s := cm.state(); s != cm.seen {
		cm.seen, cm.changedAt = s, now
		if cm.empty() {
			return
		}
		cm.localDirty, cm.serverDirty = true, true
	}
	if cm.localDirty {
		if wait := localSave - now.Sub(cm.changedAt); wait > 0 {
			c.After(wait)
		} else {
			cm.localDirty = false
			a.saveLocal(cm, true, nil)
		}
	}
	if cm.serverDirty {
		if wait := serverSave - now.Sub(cm.changedAt); wait > 0 {
			c.After(wait)
		} else {
			a.saveServer(cm)
		}
	}
}

func (a *App) draftOf(cm *composer) draft {
	return draft{Account: cm.account, MessageID: cm.messageID, To: cm.to, Cc: cm.cc, Bcc: cm.bcc, Subject: cm.subject,
		Body: cm.doc.Text(), Quote: cm.quote, InReplyTo: cm.inReplyTo, References: cm.refs, Answers: cm.answers}
}

// saveLocal writes a composer's draft to disk, its files beside it, and
// calls done, if any, once it is written.
func (a *App) saveLocal(cm *composer, pending bool, done chan<- struct{}) {
	d := a.draftOf(cm)
	d.Pending = pending
	files := cm.files
	dir := a.draftDir(cm.messageID)
	go func() {
		if done != nil {
			defer close(done)
		}
		err := os.MkdirAll(dir, 0o700)
		for i, f := range files {
			name := fmt.Sprintf("%d-%s", i, safeName(f.name))
			d.Files = append(d.Files, name)
			path := filepath.Join(dir, name)
			if _, serr := os.Stat(path); err == nil && serr != nil {
				err = os.WriteFile(path, f.data, 0o600)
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
	}()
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
	m, err := a.messageOf(cm, acc.Name, acc.Email)
	if err != nil {
		// Addresses still being typed: the draft waits for them.
		return
	}
	cm.saving, cm.serverDirty = true, false
	m.MessageID = cm.messageID
	state := cm.state()
	go func() {
		raw, _, err := mailout.Build(m, true)
		var uid uint32
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err == nil {
			uid, err = e.Append(ctx, store.RoleDrafts, raw, imap.FlagDraft, imap.FlagSeen)
		}
		if err == nil && uid != 0 {
			err = e.DiscardDrafts(ctx, "<"+cm.messageID+">", uid)
		}
		a.update(func() {
			cm.saving = false
			switch {
			case err != nil && !errors.Is(err, imapsync.ErrNoMailbox):
				log.Printf("draft on the server: %v", err)
				cm.serverDirty = true
			case cm.state() == state && !cm.sent && !cm.dropped:
				a.saveLocal(cm, false, nil)
			}
		})
	}()
}

// dropDraft forgets a composer's draft, on disk and on the server, as it
// is sent or given up.
func (a *App) dropDraft(cm *composer) {
	if cm.messageID == "" {
		return
	}
	dir := a.draftDir(cm.messageID)
	e := a.engine(cm.account)
	id := cm.messageID
	cm.localDirty, cm.serverDirty, cm.dropped = false, false, true
	go func() {
		if err := os.RemoveAll(dir); err != nil {
			log.Printf("draft: %v", err)
		}
		if e == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := e.DiscardDrafts(ctx, "<"+id+">", 0); err != nil && !errors.Is(err, imapsync.ErrNoMailbox) {
			log.Printf("draft on the server: %v", err)
		}
	}()
}

// keepDraft saves a composer closed unsent, on disk and on the server.
func (a *App) keepDraft(cm *composer) {
	if cm.empty() || cm.sent || cm.dropped || cm.messageID == "" {
		return
	}
	a.saveLocal(cm, true, nil)
	a.saveServer(cm)
}

// keepDrafts writes the drafts of the composers open to disk, as the app
// quits, waiting for them.
func (a *App) keepDrafts() {
	all := a.composers
	if a.inline != nil {
		all = append(all, a.inline)
	}
	for _, cm := range all {
		if cm.empty() || cm.sent || cm.dropped || cm.messageID == "" {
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
			a.update(func() { a.saveServer(cm) })
		}
	}()
}

// messageOf makes the message a composer holds, from an account's name and
// address.
func (a *App) messageOf(cm *composer, name, addr string) (mailout.Message, error) {
	to, err := parseTokens(cm.to)
	var cc, bcc []*mail.Address
	if err == nil {
		cc, err = parseTokens(cm.cc)
	}
	if err == nil {
		bcc, err = parseTokens(cm.bcc)
	}
	if err != nil {
		return mailout.Message{}, err
	}
	text := cm.doc.Text()
	m := mailout.Message{
		From: &mail.Address{Name: name, Address: addr}, To: to, Cc: cc, Bcc: bcc,
		Subject: strings.TrimSpace(cm.subject), Text: text.PlainText(),
		HTML:  strings.TrimPrefix(text.HTML(), "<meta charset=\"utf-8\">"),
		Quote: cm.quote, InReplyTo: cm.inReplyTo, References: cm.refs, Date: time.Now(),
		MessageID: cm.messageID,
	}
	for _, f := range cm.files {
		m.Attachments = append(m.Attachments, mailout.Attachment{Name: f.name, Type: f.typ, Data: f.data})
	}
	return m, nil
}

// editDraft opens a message of the Drafts mailbox in a composer: from what
// Fumi kept of it on disk, or else from the message itself.
func (a *App) editDraft(m store.Message) {
	for _, cm := range a.composers {
		if cm.messageID == m.MessageID {
			cm.win.Focus()
			return
		}
	}
	e := a.engine(m.Account)
	go func() {
		cm, err := a.loadDraft(m)
		if err != nil {
			cm, err = a.draftFromMessage(e, m)
		}
		a.update(func() {
			if err != nil {
				a.notice = "草稿没能打开：" + errorText(err)
				return
			}
			cm.seen = cm.state()
			a.openComposer(cm)
		})
	}()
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
	cm := newComposer(m.Account)
	cm.messageID, cm.to, cm.cc, cm.bcc, cm.subject = d.MessageID, d.To, d.Cc, d.Bcc, d.Subject
	cm.doc.SetText(d.Body)
	cm.quote, cm.inReplyTo, cm.refs, cm.answers = d.Quote, d.InReplyTo, d.References, d.Answers
	cm.showCc, cm.showBcc = len(d.Cc) > 0, len(d.Bcc) > 0
	for _, name := range d.Files {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		_, orig, _ := strings.Cut(name, "-")
		cm.files = append(cm.files, attachment{orig, mailout.TypeOf(orig), data})
	}
	return cm, nil
}

// draftFromMessage makes a composer of a draft another client saved: its
// body, quote and all, becomes what the user edits.
func (a *App) draftFromMessage(e *imapsync.Engine, m store.Message) (*composer, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	b, ok, err := a.store.Body(m.ID)
	if (!ok || err != nil) && e != nil {
		if err = e.FetchBody(ctx, m); err == nil {
			b, ok, err = a.store.Body(m.ID)
		}
	}
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("the draft's body did not come")
	}
	cm := newComposer(m.Account)
	cm.messageID, cm.subject = m.MessageID, m.Subject
	for _, ad := range m.Recipients.To {
		cm.to = append(cm.to, addressToken(ad))
	}
	for _, ad := range m.Recipients.Cc {
		cm.cc = append(cm.cc, addressToken(ad))
	}
	cm.showCc = len(cm.cc) > 0
	cm.inReplyTo, cm.refs = m.InReplyTo, m.References
	if b.HTML != "" {
		cm.doc.SetText(richtext.ParseHTML(b.HTML))
	} else {
		cm.doc.SetText(richtext.NewText(strings.TrimRight(b.Text, "\n")))
	}
	if e != nil {
		for _, p := range m.Structure.Attachments {
			data, err := e.FetchPart(ctx, m, p)
			if err != nil {
				return nil, err
			}
			cm.files = append(cm.files, attachment{p.Name, p.Type, data})
		}
	}
	return cm, nil
}
