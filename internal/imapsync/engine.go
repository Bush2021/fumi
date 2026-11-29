package imapsync

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
)

const (
	// batch is how many messages one FETCH of headers asks for: enough to
	// keep the connection busy, few enough that the list fills as they come.
	batch = 250
	// recent is how far back bodies are fetched before they are opened.
	recent = 30 * 24 * time.Hour
	// maxInline is the largest image an HTML body refers to that is
	// fetched with it.
	maxInline = 2 << 20
	// poll is how often mailboxes other than the inbox are synced, and the
	// inbox of a server without IDLE.
	poll = 5 * time.Minute
	// idleRenew is shorter than the 29 minutes after which servers may
	// drop an IDLE (RFC 2177).
	idleRenew = 25 * time.Minute
)

// Config is what an engine needs of its account.
type Config struct {
	Account  config.Account
	Password func() (string, error)
	// SMTP returns the account's SMTP server as it is now: the user may set
	// it after the engine started.
	SMTP  func() config.Server
	Store *store.Store
	// Metered tells a connection that counts the data, on which bodies are
	// fetched only as they are opened.
	Metered func() bool
	// Status receives each change of state, on the engine's goroutine.
	Status func(backend.Status)
	// Refused receives the server's refusal of an op, which the cache has
	// taken back, on the engine's goroutine.
	Refused func(error)
}

// Engine syncs one account. Run it on a goroutine of its own.
type Engine struct {
	cfg  Config
	wake chan struct{}
	kick chan struct{} // ops were enqueued

	mu        sync.Mutex
	mailboxes map[int64]store.Mailbox
	fetchConn *imapclient.Client // for the bodies the user opens
	selected  string             // fetchConn's mailbox
	fetchMu   sync.Mutex
}

func New(cfg Config) *Engine {
	return &Engine{cfg: cfg, wake: make(chan struct{}, 1), kick: make(chan struct{}, 1), mailboxes: map[int64]store.Mailbox{}}
}

// Wake syncs every mailbox now, and signs in again after a failure.
func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Kick makes the ops of the account enqueued since it last looked, or
// waits for them to be due.
func (e *Engine) Kick() {
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

func (e *Engine) status(s backend.State, err error) {
	if e.cfg.Status != nil {
		e.cfg.Status(backend.Status{State: s, Err: err})
	}
}

func (e *Engine) dial(ctx context.Context, h *imapclient.UnilateralDataHandler) (*imapclient.Client, error) {
	pw, err := e.cfg.Password()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", backend.ErrAuth, err)
	}
	a := e.cfg.Account
	return dial(ctx, a.IMAP, a.Username, pw, h)
}

// Run syncs until ctx is done, connecting again after errors.
func (e *Engine) Run(ctx context.Context) {
	defer e.closeFetch()
	wait := 5 * time.Second
	for {
		e.status(backend.Connecting, nil)
		err := e.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, backend.ErrAuth) {
			e.status(backend.Failed, err)
			// A refused password waits for the user to give another.
			select {
			case <-ctx.Done():
				return
			case <-e.wake:
				continue
			}
		}
		log.Printf("imap %s: %v", e.cfg.Account.Label(), err)
		e.status(backend.Offline, err)
		select {
		case <-ctx.Done():
			return
		case <-e.wake:
			wait = 5 * time.Second
		case <-time.After(wait):
			wait = min(wait*2, 5*time.Minute)
		}
	}
}

// session syncs over one connection until it fails.
func (e *Engine) session(ctx context.Context) error {
	c, err := e.dial(ctx, nil)
	if err != nil {
		return err
	}
	defer c.Close()
	e.status(backend.Syncing, nil)
	boxes, err := e.listMailboxes(c)
	if err != nil {
		return err
	}
	if err := e.runOps(ctx, c); err != nil {
		return err
	}
	if err := e.syncAll(ctx, c, boxes); err != nil {
		return err
	}
	e.status(backend.Ready, nil)

	inboxChanged := make(chan struct{}, 1)
	idleCtx, stopIdle := context.WithCancel(ctx)
	defer stopIdle()
	inbox, hasInbox := find(boxes, store.RoleInbox)
	if hasInbox && c.Caps().Has(imap.CapIdle) {
		go e.idle(idleCtx, inbox.Name, inboxChanged)
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	due := time.NewTimer(0)
	defer due.Stop()
	e.schedule(due)
	for {
		select {
		case <-e.kick:
			e.schedule(due)
		case <-due.C:
			if err := e.runOps(ctx, c); err != nil {
				return err
			}
			e.schedule(due)
		case <-ctx.Done():
			c.Logout().Wait()
			return ctx.Err()
		case <-c.Closed():
			return errors.New("the server closed the connection")
		case <-inboxChanged:
			e.status(backend.Syncing, nil)
			if err := e.syncMailbox(ctx, c, inbox); err != nil {
				return err
			}
			e.status(backend.Ready, nil)
		case <-e.wake:
			e.status(backend.Syncing, nil)
			if boxes, err = e.listMailboxes(c); err != nil {
				return err
			}
			if err := e.syncAll(ctx, c, boxes); err != nil {
				return err
			}
			e.status(backend.Ready, nil)
		case <-ticker.C:
			e.status(backend.Syncing, nil)
			if err := e.syncAll(ctx, c, boxes); err != nil {
				return err
			}
			e.status(backend.Ready, nil)
		}
	}
}

func find(boxes []store.Mailbox, role string) (store.Mailbox, bool) {
	for _, b := range boxes {
		if b.Role == role {
			return b, true
		}
	}
	return store.Mailbox{}, false
}

// listMailboxes lists the server's mailboxes into the cache.
func (e *Engine) listMailboxes(c *imapclient.Client) ([]store.Mailbox, error) {
	opts := &imap.ListOptions{}
	if c.Caps().Has(imap.CapSpecialUse) {
		opts.ReturnSpecialUse = true
	}
	list, err := c.List("", "*", opts).Collect()
	if err != nil {
		return nil, err
	}
	var boxes []store.Mailbox
	inbox := false
	for _, d := range list {
		r := role(d)
		if r == store.RoleInbox {
			if inbox {
				r = ""
			}
			inbox = true
		}
		delim := ""
		if d.Delim != 0 {
			delim = string(d.Delim)
		}
		noSelect := slices.Contains(d.Attrs, imap.MailboxAttrNoSelect) || slices.Contains(d.Attrs, imap.MailboxAttrNonExistent)
		boxes = append(boxes, store.Mailbox{Name: d.Mailbox, Delim: delim, Role: r, NoSelect: noSelect})
	}
	boxes, err = e.cfg.Store.SetMailboxes(e.cfg.Account.ID, boxes)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	clear(e.mailboxes)
	for _, b := range boxes {
		e.mailboxes[b.ID] = b
	}
	e.mu.Unlock()
	return boxes, nil
}

// order is the order mailboxes sync in: what the user reads first.
var order = map[string]int{store.RoleInbox: 0, store.RoleSent: 1, store.RoleDrafts: 2, store.RoleArchive: 3, "": 4,
	store.RoleFlagged: 5, store.RoleAll: 6, store.RoleJunk: 7, store.RoleTrash: 8}

func (e *Engine) syncAll(ctx context.Context, c *imapclient.Client, boxes []store.Mailbox) error {
	boxes = slices.Clone(boxes)
	slices.SortStableFunc(boxes, func(a, b store.Mailbox) int { return order[a.Role] - order[b.Role] })
	for _, b := range boxes {
		if b.NoSelect {
			continue
		}
		// What the user does waits for no more than a mailbox's sync.
		select {
		case <-e.kick:
			if err := e.runOps(ctx, c); err != nil {
				return err
			}
			e.Kick()
		default:
		}
		if err := e.syncMailbox(ctx, c, b); err != nil {
			return err
		}
	}
	return nil
}

// syncMailbox brings a mailbox of the cache in step with the server: the
// messages that came, those that went, and the flags that changed.
func (e *Engine) syncMailbox(ctx context.Context, c *imapclient.Client, b store.Mailbox) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The cache's state, which the mailbox given may be older than.
	e.mu.Lock()
	if cur, ok := e.mailboxes[b.ID]; ok {
		b = cur
	}
	e.mu.Unlock()
	condstore := c.Caps().Has(imap.CapCondStore)
	sel, err := c.Select(b.Name, &imap.SelectOptions{ReadOnly: true, CondStore: condstore}).Wait()
	if err != nil {
		// A mailbox that went since it was listed is gone at the next list.
		if _, ok := errors.AsType[*imap.Error](err); ok {
			log.Printf("imap %s: %s: %v", e.cfg.Account.Label(), b.Name, err)
			return nil
		}
		return err
	}
	account := e.cfg.Account.ID
	if b.UIDValidity != 0 && sel.UIDValidity != b.UIDValidity {
		if err := e.cfg.Store.ResetMailbox(account, b.ID); err != nil {
			return err
		}
		b.UIDNext, b.ModSeq = 0, 0
	}
	local, err := e.cfg.Store.UIDs(b.ID)
	if err != nil {
		return err
	}
	if sel.NumMessages == 0 {
		if err := e.cfg.Store.RemoveUIDs(account, b.ID, local); err != nil {
			return err
		}
		return e.saveState(b, sel)
	}

	var server []uint32 // every UID on the server, when listed
	all := func() error {
		data, err := c.UIDSearch(&imap.SearchCriteria{}, nil).Wait()
		if err != nil {
			return err
		}
		server = uids(data.AllUIDs())
		return nil
	}
	var missing []uint32
	if b.UIDNext == 0 || len(local) == 0 {
		if err := all(); err != nil {
			return err
		}
		missing = minus(server, local)
	} else if uint32(sel.UIDNext) > b.UIDNext {
		set := imap.UIDSet{}
		set.AddRange(imap.UID(b.UIDNext), 0)
		data, err := c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{set}}, nil).Wait()
		if err != nil {
			return err
		}
		for _, u := range uids(data.AllUIDs()) {
			if u >= b.UIDNext {
				missing = append(missing, u)
			}
		}
	}
	// With QRESYNC the server tells which cached messages went, along with
	// the flags that changed.
	flagsSynced := false
	if c.Enabled().Has(imap.CapQResync) && b.ModSeq != 0 && len(local) > 0 {
		gone, err := e.syncFlags(c, b, sel, local)
		if err != nil {
			return err
		}
		if err := e.cfg.Store.RemoveUIDs(account, b.ID, gone); err != nil {
			return err
		}
		local = minus(local, gone)
		flagsSynced = true
	}
	// Messages expunged, or left out by a sync that stopped half way, make
	// the counts differ: the lists of UIDs tell which.
	if int(sel.NumMessages) != len(local)+len(missing) {
		if server == nil {
			if err := all(); err != nil {
				return err
			}
		}
		if err := e.cfg.Store.RemoveUIDs(account, b.ID, minus(local, server)); err != nil {
			return err
		}
		missing = minus(server, local)
		local = minus(local, minus(local, server))
	}
	if err := e.fetchNew(ctx, c, b, missing); err != nil {
		return err
	}
	if len(local) > 0 && !flagsSynced {
		if _, err := e.syncFlags(c, b, sel, local); err != nil {
			return err
		}
	}
	if err := e.saveState(b, sel); err != nil {
		return err
	}
	if err := e.prefetch(ctx, c, b); err != nil {
		return err
	}
	return e.snippets(ctx, c, b)
}

func (e *Engine) saveState(b store.Mailbox, sel *imap.SelectData) error {
	b.UIDValidity, b.UIDNext, b.ModSeq = sel.UIDValidity, uint32(sel.UIDNext), sel.HighestModSeq
	if err := e.cfg.Store.SetMailboxState(b.ID, b.UIDValidity, b.UIDNext, b.ModSeq); err != nil {
		return err
	}
	e.mu.Lock()
	e.mailboxes[b.ID] = b
	e.mu.Unlock()
	return nil
}

// fetchNew fetches the headers of messages the cache lacks, the newest
// first, so that the top of the list fills first.
func (e *Engine) fetchNew(ctx context.Context, c *imapclient.Client, b store.Mailbox, missing []uint32) error {
	slices.Sort(missing)
	for end := len(missing); end > 0; end -= batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		start := max(0, end-batch)
		set := imap.UIDSet{}
		for _, u := range missing[start:end] {
			set.AddNum(imap.UID(u))
		}
		bufs, err := c.Fetch(set, fetchHeaders).Collect()
		if err != nil {
			return err
		}
		msgs := make([]store.Message, 0, len(bufs))
		for _, buf := range bufs {
			if buf.UID != 0 {
				msgs = append(msgs, message(e.cfg.Account.ID, b.ID, buf))
			}
		}
		if err := e.cfg.Store.AddMessages(msgs); err != nil {
			return err
		}
	}
	return nil
}

// syncFlags reads the flags of the messages the cache has: those changed
// since the last sync where the server tells (CONDSTORE), or else all. It
// returns those of them the server says went since (QRESYNC).
func (e *Engine) syncFlags(c *imapclient.Client, b store.Mailbox, sel *imap.SelectData, local []uint32) ([]uint32, error) {
	opts := &imap.FetchOptions{UID: true, Flags: true}
	if b.ModSeq != 0 && sel.HighestModSeq != 0 {
		if sel.HighestModSeq == b.ModSeq {
			return nil, nil
		}
		opts.ChangedSince = b.ModSeq
		opts.Vanished = c.Enabled().Has(imap.CapQResync)
	}
	set := imap.UIDSet{}
	set.AddRange(imap.UID(local[0]), imap.UID(local[len(local)-1]))
	cmd := c.Fetch(set, opts)
	bufs, err := cmd.Collect()
	if err != nil {
		return nil, err
	}
	var gone []uint32
	if vanished, ok := cmd.Vanished().Nums(); ok {
		gone = intersect(local, uids(vanished))
	}
	changed := map[uint32]store.Flags{}
	for _, buf := range bufs {
		if buf.UID != 0 {
			changed[uint32(buf.UID)] = flags(buf.Flags)
		}
	}
	if err := e.cfg.Store.SetFlags(e.cfg.Account.ID, b.ID, changed); err != nil {
		return nil, err
	}
	return gone, nil
}

// prefetch fetches the bodies of the recent messages of the mailboxes
// read most, so that they open at once and are found by their words.
func (e *Engine) prefetch(ctx context.Context, c *imapclient.Client, b store.Mailbox) error {
	if b.Role != store.RoleInbox && b.Role != store.RoleSent {
		return nil
	}
	if e.cfg.Metered != nil && e.cfg.Metered() {
		return nil
	}
	for {
		msgs, err := e.cfg.Store.WithoutBodies(b.ID, time.Now().Add(-recent), 50)
		if err != nil || len(msgs) == 0 {
			return err
		}
		for _, m := range msgs {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := e.fetchBody(c, m); err != nil {
				return err
			}
		}
	}
}

// snippetSize is how much of a message's text a snippet is made of: an
// HTML part's start is mostly its styles.
var snippetSize = map[bool]int64{false: 2 << 10, true: 16 << 10}

// snippets fetches the start of the text of the messages prefetch left,
// for the list to show what they say, 100 at a time to at most 1000 a
// sync.
func (e *Engine) snippets(ctx context.Context, c *imapclient.Client, b store.Mailbox) error {
	if e.cfg.Metered != nil && e.cfg.Metered() {
		return nil
	}
	for range 10 {
		msgs, err := e.cfg.Store.WithoutSnippets(b.ID, 100)
		if err != nil || len(msgs) == 0 {
			return err
		}
		type key struct {
			path string
			html bool
		}
		groups := map[key][]store.Message{}
		parts := map[key]mailmime.Part{}
		got := map[int64]string{}
		for _, m := range msgs {
			p, html := m.Structure.Text, false
			if p == nil {
				p, html = m.Structure.HTML, true
			}
			if p == nil {
				got[m.ID] = " "
				continue
			}
			k := key{fmt.Sprint(p.Path), html}
			groups[k] = append(groups[k], m)
			parts[k] = *p
		}
		for k, ms := range groups {
			if err := ctx.Err(); err != nil {
				return err
			}
			p := parts[k]
			section := &imap.FetchItemBodySection{Part: p.Path, Peek: true, Partial: &imap.SectionPartial{Size: snippetSize[k.html]}}
			var uids imap.UIDSet
			for _, m := range ms {
				uids.AddNum(imap.UID(m.UID))
			}
			bufs, err := c.Fetch(uids, &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{section}}).Collect()
			if err != nil {
				return err
			}
			byUID := map[imap.UID]*imapclient.FetchMessageBuffer{}
			for _, buf := range bufs {
				byUID[buf.UID] = buf
			}
			for _, m := range ms {
				sn := ""
				if buf := byUID[imap.UID(m.UID)]; buf != nil {
					// The part's own charset and encoding, as the message's
					// structure says them.
					mp := m.Structure.Text
					if k.html {
						mp = m.Structure.HTML
					}
					text := mailmime.Text(*mp, buf.FindBodySection(section))
					if k.html {
						text = mailmime.HTMLText(text)
					}
					sn = mailmime.Snippet(text, 200)
				}
				if sn == "" {
					sn = " "
				}
				got[m.ID] = sn
			}
		}
		if err := e.cfg.Store.SaveSnippets(e.cfg.Account.ID, b.ID, got); err != nil {
			return err
		}
	}
	return nil
}

// fetchBody fetches a message's text and the images its HTML shows into
// the cache, over a connection with its mailbox selected.
func (e *Engine) fetchBody(c *imapclient.Client, m store.Message) error {
	parts := m.Structure.BodyParts(maxInline)
	opts := &imap.FetchOptions{UID: true}
	for _, p := range parts {
		opts.BodySection = append(opts.BodySection, &imap.FetchItemBodySection{Part: p.Path, Peek: true})
	}
	var buf *imapclient.FetchMessageBuffer
	if len(parts) > 0 {
		bufs, err := c.Fetch(imap.UIDSetNum(imap.UID(m.UID)), opts).Collect()
		if err != nil {
			return err
		}
		if len(bufs) == 0 {
			// Expunged since the sync listed it. Left in the cache, it would
			// be the next message prefetch asks for, over and over.
			return e.cfg.Store.RemoveUIDs(e.cfg.Account.ID, m.Mailbox, []uint32{m.UID})
		}
		buf = bufs[0]
	}
	var body store.Body
	var inline []store.Inline
	for i, p := range parts {
		raw := buf.FindBodySection(opts.BodySection[i])
		switch {
		case m.Structure.Text != nil && slices.Equal(p.Path, m.Structure.Text.Path):
			body.Text = mailmime.Text(p, raw)
		case m.Structure.HTML != nil && slices.Equal(p.Path, m.Structure.HTML.Path):
			body.HTML = mailmime.Text(p, raw)
		case m.Structure.Calendar != nil && slices.Equal(p.Path, m.Structure.Calendar.Path):
			body.Calendar = mailmime.Text(p, raw)
		default:
			inline = append(inline, store.Inline{CID: p.ContentID, Type: p.Type, Data: mailmime.Bytes(p, raw)})
		}
	}
	words := body.Text
	if words == "" {
		words = mailmime.HTMLText(body.HTML)
	}
	return e.cfg.Store.SaveBody(e.cfg.Account.ID, m.ID, body, inline, mailmime.Snippet(words, 200), words)
}

// FetchBody fetches the body of a message the user opens, over a
// connection of its own so that it does not wait for a sync.
func (e *Engine) FetchBody(ctx context.Context, m store.Message) error {
	e.fetchMu.Lock()
	defer e.fetchMu.Unlock()
	e.mu.Lock()
	b, ok := e.mailboxes[m.Mailbox]
	e.mu.Unlock()
	if !ok {
		boxes, err := e.cfg.Store.Mailboxes(e.cfg.Account.ID)
		if err != nil {
			return err
		}
		if b, ok = find2(boxes, m.Mailbox); !ok {
			return errors.New("the message's mailbox is gone")
		}
	}
	for attempt := 0; ; attempt++ {
		err := e.fetchOn(ctx, b.Name, m)
		if err == nil || attempt == 1 || errors.Is(err, backend.ErrAuth) || ctx.Err() != nil {
			return err
		}
		// A connection the server dropped while idle: once more on a new one.
		e.closeFetch()
	}
}

// FetchPart fetches one part of a message, as an attachment the user
// opens, decoded.
func (e *Engine) FetchPart(ctx context.Context, m store.Message, p mailmime.Part) ([]byte, error) {
	data, err := e.section(ctx, m, &imap.FetchItemBodySection{Part: p.Path, Peek: true})
	if err != nil {
		return nil, err
	}
	return mailmime.Bytes(p, data), nil
}

func (e *Engine) FetchRaw(ctx context.Context, m store.Message) ([]byte, error) {
	return e.section(ctx, m, &imap.FetchItemBodySection{Peek: true})
}

// section fetches a section of a message on the fetch connection.
func (e *Engine) section(ctx context.Context, m store.Message, section *imap.FetchItemBodySection) ([]byte, error) {
	e.fetchMu.Lock()
	defer e.fetchMu.Unlock()
	boxes, err := e.cfg.Store.Mailboxes(e.cfg.Account.ID)
	if err != nil {
		return nil, err
	}
	b, ok := find2(boxes, m.Mailbox)
	if !ok {
		return nil, errors.New("the message's mailbox is gone")
	}
	var data []byte
	for attempt := 0; ; attempt++ {
		data, err = e.sectionOn(ctx, b.Name, m.UID, section)
		if err == nil || attempt == 1 || errors.Is(err, backend.ErrAuth) || ctx.Err() != nil {
			return data, err
		}
		e.closeFetch()
	}
}

func (e *Engine) sectionOn(ctx context.Context, mailbox string, uid uint32, section *imap.FetchItemBodySection) ([]byte, error) {
	if err := e.selectFetch(ctx, mailbox); err != nil {
		return nil, err
	}
	bufs, err := e.fetchConn.Fetch(imap.UIDSetNum(imap.UID(uid)), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{section}}).Collect()
	if err != nil {
		return nil, err
	}
	if len(bufs) == 0 {
		return nil, errors.New("the message is gone from the server")
	}
	return bufs[0].FindBodySection(section), nil
}

func find2(boxes []store.Mailbox, id int64) (store.Mailbox, bool) {
	for _, b := range boxes {
		if b.ID == id {
			return b, true
		}
	}
	return store.Mailbox{}, false
}

func (e *Engine) fetchOn(ctx context.Context, mailbox string, m store.Message) error {
	if err := e.selectFetch(ctx, mailbox); err != nil {
		return err
	}
	return e.fetchBody(e.fetchConn, m)
}

// selectFetch makes the connection for what the user opens, with mailbox
// selected.
func (e *Engine) selectFetch(ctx context.Context, mailbox string) error {
	if e.fetchConn == nil {
		c, err := e.dial(ctx, nil)
		if err != nil {
			return err
		}
		e.fetchConn, e.selected = c, ""
	}
	if e.selected != mailbox {
		if _, err := e.fetchConn.Select(mailbox, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
			return err
		}
		e.selected = mailbox
	}
	return nil
}

func (e *Engine) closeFetch() {
	if e.fetchConn != nil {
		e.fetchConn.Close()
		e.fetchConn, e.selected = nil, ""
	}
}

// idle waits on a connection of its own for news of the inbox, and tells
// changed when there is some.
func (e *Engine) idle(ctx context.Context, inbox string, changed chan<- struct{}) {
	notify := func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	h := &imapclient.UnilateralDataHandler{
		Expunge:  func(uint32) { notify() },
		Vanished: func(imap.UIDSet, bool) { notify() },
		Mailbox: func(d *imapclient.UnilateralDataMailbox) {
			if d.NumMessages != nil {
				notify()
			}
		},
		Fetch: func(*imapclient.FetchMessageData) { notify() },
	}
	for ctx.Err() == nil {
		err := e.idleOnce(ctx, inbox, h)
		if ctx.Err() != nil {
			return
		}
		log.Printf("imap %s: idle: %v", e.cfg.Account.Label(), err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

func (e *Engine) idleOnce(ctx context.Context, inbox string, h *imapclient.UnilateralDataHandler) error {
	c, err := e.dial(ctx, h)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := c.Select(inbox, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		return err
	}
	for {
		cmd, err := c.Idle()
		if err != nil {
			return err
		}
		timer := time.NewTimer(idleRenew)
		select {
		case <-ctx.Done():
		case <-timer.C:
		case <-c.Closed():
		}
		timer.Stop()
		if err := cmd.Close(); err != nil {
			return err
		}
		if err := cmd.Wait(); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func uids(list []imap.UID) []uint32 {
	out := make([]uint32, len(list))
	for i, u := range list {
		out[i] = uint32(u)
	}
	slices.Sort(out)
	return out
}

// intersect returns the UIDs of a also in b, both sorted.
func intersect(a, b []uint32) []uint32 {
	return minus(a, minus(a, b))
}

// minus returns the UIDs of a not in b, both sorted.
func minus(a, b []uint32) []uint32 {
	var out []uint32
	j := 0
	for _, u := range a {
		for j < len(b) && b[j] < u {
			j++
		}
		if j < len(b) && b[j] == u {
			continue
		}
		out = append(out, u)
	}
	return out
}
