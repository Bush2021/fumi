// Package gmail keeps the cache of a Gmail account in step with it through
// the Gmail API. Labels are mailboxes, as in Gmail's own IMAP: a message is
// in the mailbox of each of its labels and in All Mail, unless it is in the
// trash or the spam. The first sync reads the newest mail first and the
// rest a little each round, within the API's quota; then the history of
// changes keeps the cache in step.
package gmail

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
)

const (
	// DefaultBase is the Gmail API's URL for the signed-in user.
	DefaultBase = "https://gmail.googleapis.com/gmail/v1/users/me"
	poll        = 30 * time.Second
	// backfillRound is how many older messages a round of the first sync
	// reads before it looks at the news again.
	backfillRound = 200
	recent        = 30 * 24 * time.Hour
	// allName is the mailbox of every message but the trash's and the
	// spam's, which has no label.
	allName = "[Gmail]/All Mail"
)

// Quota units of the calls (developers.google.com/workspace/gmail/api/reference/quota).
const (
	costGet     = 20
	costGetRaw  = 60
	costList    = 5
	costHistory = 2
	costModify  = 5
	costSend    = 100
	costDraft   = 10
	costProfile = 1
	costLabels  = 1
)

// headers are the header fields the sync reads.
var headers = []string{"From", "To", "Cc", "Bcc", "Reply-To", "Subject", "Date", "Message-ID", "In-Reply-To", "References",
	"List-Unsubscribe", "List-Unsubscribe-Post", "List-Id", "Precedence", "Auto-Submitted", "Content-Type"}

// Config is what an engine needs of its account.
type Config struct {
	Account config.Account
	Tokens  oauth2.TokenSource
	HTTP    *http.Client
	Base    string
	Store   *store.Store
	Metered func() bool
	Status  func(backend.Status)
	Refused func(error)
	// PerMinute is the quota the engine keeps under, in units a minute:
	// 6000 a user by default, of which it uses most.
	PerMinute int
}

// ErrNoExpunge is a delete for good, which needs a wider scope than Fumi
// asks for; Gmail empties the trash after 30 days itself.
var ErrNoExpunge = errors.New("gmail: messages are deleted for good only by Gmail, after 30 days in the trash")

// Engine syncs one account.
type Engine struct {
	cfg   Config
	api   *backend.REST
	quota *limiter
	wake  chan struct{}
	kick  chan struct{}
	mu    sync.Mutex
	// draftMu lets a draft be saved or discarded at a time: one discarded
	// while its first save is under way would stay on the server.
	draftMu sync.Mutex
	// ready tells a sync that came through since the last error: the
	// polls after it say nothing, rather than flashing "syncing".
	ready bool
}

var _ backend.Engine = (*Engine)(nil)

func New(cfg Config) *Engine {
	if cfg.Base == "" {
		cfg.Base = DefaultBase
	}
	if cfg.HTTP == nil {
		cfg.HTTP = http.DefaultClient
	}
	if cfg.PerMinute == 0 {
		cfg.PerMinute = 5000
	}
	return &Engine{cfg: cfg, api: &backend.REST{HTTP: cfg.HTTP, Tokens: cfg.Tokens, Base: cfg.Base},
		quota: newLimiter(cfg.PerMinute), wake: make(chan struct{}, 1), kick: make(chan struct{}, 1)}
}

func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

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

func (e *Engine) account() string { return e.cfg.Account.ID }

// call makes an API call within the quota.
func (e *Engine) call(ctx context.Context, cost int, r backend.Request, out any) error {
	if err := e.quota.wait(ctx, cost); err != nil {
		return err
	}
	return e.api.Do(ctx, r, out)
}

func (e *Engine) Run(ctx context.Context) {
	wait := 5 * time.Second
	for ctx.Err() == nil {
		if !e.ready {
			e.status(backend.Connecting, nil)
		}
		more, err := e.syncOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		next := poll
		e.ready = err == nil && !more
		switch {
		case errors.Is(err, backend.ErrAuth):
			e.status(backend.Failed, err)
			next = 24 * time.Hour
		case err != nil && backend.StatusOf(err) == 0:
			log.Printf("gmail %s: %v", e.cfg.Account.Label(), err)
			e.status(backend.Offline, err)
			next = wait
			wait = min(wait*2, 5*time.Minute)
		case err != nil:
			log.Printf("gmail %s: %v", e.cfg.Account.Label(), err)
			e.status(backend.Ready, nil)
		default:
			wait = 5 * time.Second
			if more {
				// The first sync goes on, the quota setting its pace.
				next = 0
				if !e.ready {
					e.status(backend.Syncing, nil)
				}
			} else {
				e.status(backend.Ready, nil)
			}
		}
		if due, ok := e.cfg.Store.NextOp(e.account()); ok && err == nil {
			next = min(next, max(time.Until(due), 0))
		}
		select {
		case <-ctx.Done():
			return
		case <-e.wake:
		case <-e.kick:
		case <-time.After(next):
		}
	}
}

// cursor is where the sync got to, kept on the All Mail mailbox.
type cursor struct {
	History  string // the history ID the cache is in step with
	Backfill string // the page of the list of every message the first sync reads next
	Done     bool   // the first sync read every message
}

// syncOnce makes the due ops, reads the news, and goes on with the first
// sync; more tells that it has more to read.
func (e *Engine) syncOnce(ctx context.Context) (more bool, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	boxes, err := e.syncLabels(ctx)
	if err != nil {
		return false, err
	}
	all := find(boxes, store.RoleAll)
	var c cursor
	json.Unmarshal([]byte(all.Cursor), &c)
	if err := e.runOps(ctx, boxes); err != nil {
		return false, err
	}
	if !e.ready {
		e.status(backend.Syncing, nil)
	}
	if c.History == "" {
		h, err := e.now(ctx)
		if err != nil {
			return false, err
		}
		c = cursor{History: h}
	} else {
		h, err := e.history(ctx, boxes, c.History)
		if backend.StatusOf(err) == http.StatusNotFound {
			// The history is gone that far back. What came since, the
			// backfill finds: it reads the messages the cache lacks.
			if h, err = e.now(ctx); err == nil {
				err = e.relist(ctx, boxes)
			}
			c = cursor{}
		}
		if err != nil {
			return false, err
		}
		c.History = h
	}
	if err := e.saveCursor(all.ID, c); err != nil {
		return false, err
	}
	if !c.Done {
		if c, err = e.backfill(ctx, boxes, c); err != nil {
			return false, err
		}
		if err := e.saveCursor(all.ID, c); err != nil {
			return false, err
		}
	}
	if e.cfg.Metered == nil || !e.cfg.Metered() {
		e.prefetch(ctx, boxes)
	}
	return !c.Done, nil
}

// now returns the history ID of the account as it is.
func (e *Engine) now(ctx context.Context) (string, error) {
	var p struct {
		HistoryID string `json:"historyId"`
	}
	err := e.call(ctx, costProfile, backend.Request{Method: "GET", Path: "/profile"}, &p)
	return p.HistoryID, err
}

// list returns the IDs of the messages of a label, or of every message.
func (e *Engine) list(ctx context.Context, label string) ([]string, error) {
	q := url.Values{"maxResults": {"500"}, "includeSpamTrash": {"true"}}
	if label != "" {
		q.Set("labelIds", label)
	}
	var out []string
	for {
		var resp struct {
			Messages []struct {
				ID string `json:"id"`
			} `json:"messages"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := e.call(ctx, costList, backend.Request{Method: "GET", Path: "/messages?" + q.Encode()}, &resp); err != nil {
			return nil, err
		}
		for _, m := range resp.Messages {
			out = append(out, m.ID)
		}
		if resp.NextPageToken == "" {
			return out, nil
		}
		q.Set("pageToken", resp.NextPageToken)
	}
}

// relist brings the messages the cache has in step without the history,
// from lists of IDs alone: 500 messages a call, where reading them again
// takes a call each. They keep their bodies and the ops on them.
func (e *Engine) relist(ctx context.Context, boxes []store.Mailbox) error {
	type cached struct {
		in    []int64       // its mailboxes, in the order of boxes
		flags []store.Flags // in each: an op changes those of one copy
	}
	have := map[string]cached{}
	for _, b := range boxes {
		remotes, err := e.cfg.Store.Remotes(b.ID)
		if err != nil {
			return err
		}
		for id, f := range remotes {
			have[id] = cached{append(have[id].in, b.ID), append(have[id].flags, f)}
		}
	}
	every, err := e.list(ctx, "")
	if err != nil {
		return err
	}
	labels := map[string][]string{} // of each message on the server
	for _, id := range every {
		labels[id] = nil
	}
	names := []string{"UNREAD"}
	for _, b := range boxes {
		if b.Remote != "" {
			names = append(names, b.Remote)
		}
	}
	for _, name := range names {
		ids, err := e.list(ctx, name)
		if err != nil {
			return err
		}
		for _, id := range ids {
			labels[id] = append(labels[id], name)
		}
	}
	var gone []string
	flags := map[string]store.Flags{}
	for id, c := range have {
		l, ok := labels[id]
		if !ok {
			gone = append(gone, id)
			continue
		}
		var want []int64
		for _, b := range mailboxesOf(boxes, l) {
			want = append(want, b.ID)
		}
		if slices.Equal(want, c.in) {
			f := flagsOf(l)
			if slices.ContainsFunc(c.flags, func(old store.Flags) bool { return old != f }) {
				flags[id] = f
			}
			continue
		}
		copies, err := e.cfg.Store.ByRemote(e.account(), id)
		if err == nil && len(copies) > 0 {
			err = e.place(boxes, copies[0], l)
		}
		if err != nil {
			return err
		}
	}
	if err := e.cfg.Store.RemoveRemotes(e.account(), 0, gone); err != nil {
		return err
	}
	return e.cfg.Store.SetRemoteFlags(e.account(), flags)
}

func (e *Engine) saveCursor(id int64, c cursor) error {
	b, _ := json.Marshal(c)
	return e.cfg.Store.SetCursor(id, string(b))
}

func find(boxes []store.Mailbox, role string) store.Mailbox {
	for _, b := range boxes {
		if b.Role == role {
			return b
		}
	}
	return store.Mailbox{}
}

// systemLabels are the labels shown as mailboxes of a role.
var systemLabels = map[string]string{"INBOX": store.RoleInbox, "SENT": store.RoleSent, "DRAFT": store.RoleDrafts,
	"TRASH": store.RoleTrash, "SPAM": store.RoleJunk, "STARRED": store.RoleFlagged}

// syncLabels reads the labels into mailboxes, with All Mail.
func (e *Engine) syncLabels(ctx context.Context) ([]store.Mailbox, error) {
	var resp struct {
		Labels []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"labels"`
	}
	if err := e.call(ctx, costLabels, backend.Request{Method: "GET", Path: "/labels"}, &resp); err != nil {
		return nil, err
	}
	list := []store.Mailbox{{Name: allName, Delim: "/", Role: store.RoleAll}}
	for _, l := range resp.Labels {
		role, system := systemLabels[l.ID]
		switch {
		case system:
			list = append(list, store.Mailbox{Name: l.ID, Delim: "/", Role: role, Remote: l.ID})
		case l.Type == "user":
			list = append(list, store.Mailbox{Name: l.Name, Delim: "/", Remote: l.ID})
		}
	}
	return e.cfg.Store.SetMailboxes(e.account(), list)
}

// metadata is a message as format=metadata gives it.
type metadata struct {
	ID           string   `json:"id"`
	ThreadID     string   `json:"threadId"`
	LabelIDs     []string `json:"labelIds"`
	Snippet      string   `json:"snippet"`
	InternalDate string   `json:"internalDate"`
	SizeEstimate uint32   `json:"sizeEstimate"`
	Payload      struct {
		Headers []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"headers"`
	} `json:"payload"`
}

func (e *Engine) metadata(ctx context.Context, id string) (metadata, error) {
	q := url.Values{"format": {"metadata"}}
	for _, h := range headers {
		q.Add("metadataHeaders", h)
	}
	var m metadata
	err := e.call(ctx, costGet, backend.Request{Method: "GET", Path: "/messages/" + id + "?" + q.Encode()}, &m)
	return m, err
}

var decoder = mime.WordDecoder{}

func decodeWords(s string) string {
	if d, err := decoder.DecodeHeader(s); err == nil {
		return d
	}
	return s
}

func addressList(s string) []store.Address {
	list, err := (&mail.AddressParser{WordDecoder: &decoder}).ParseList(s)
	if err != nil {
		return nil
	}
	out := make([]store.Address, 0, len(list))
	for _, a := range list {
		out = append(out, store.Address{Name: strings.TrimSpace(a.Name), Addr: strings.ToLower(a.Address)})
	}
	return out
}

func ids(s string) []string {
	var out []string
	for {
		i := strings.IndexByte(s, '<')
		if i < 0 {
			return out
		}
		j := strings.IndexByte(s[i:], '>')
		if j < 0 {
			return out
		}
		if id := strings.TrimSpace(s[i+1 : i+j]); id != "" {
			out = append(out, id)
		}
		s = s[i+j+1:]
	}
}

func flagsOf(labels []string) store.Flags {
	var f store.Flags
	if !slices.Contains(labels, "UNREAD") {
		f |= store.Seen
	}
	if slices.Contains(labels, "STARRED") {
		f |= store.Flagged
	}
	if slices.Contains(labels, "DRAFT") {
		f |= store.Draft
	}
	return f
}

// convert makes the cache's message of Gmail's, before its mailbox is set.
func (e *Engine) convert(m metadata) store.Message {
	h := map[string]string{}
	for _, f := range m.Payload.Headers {
		if _, ok := h[strings.ToLower(f.Name)]; !ok {
			h[strings.ToLower(f.Name)] = f.Value
		}
	}
	out := store.Message{Account: e.account(), Remote: m.ID, Subject: decodeWords(h["subject"]), Flags: flagsOf(m.LabelIDs),
		Size: m.SizeEstimate, Snippet: m.Snippet, ListUnsubscribe: strings.Join(strings.Fields(h["list-unsubscribe"]), " "),
		OneClick: mailmime.IsOneClick(h["list-unsubscribe-post"])}
	if ms, err := strconv.ParseInt(m.InternalDate, 10, 64); err == nil {
		out.Date = time.UnixMilli(ms)
	}
	if from := addressList(h["from"]); len(from) > 0 {
		out.From = from[0]
	}
	out.Recipients = store.Recipients{To: addressList(h["to"]), Cc: addressList(h["cc"]), Bcc: addressList(h["bcc"]), ReplyTo: addressList(h["reply-to"])}
	if mid := ids(h["message-id"]); len(mid) > 0 {
		out.MessageID = mid[0]
	}
	if irt := ids(h["in-reply-to"]); len(irt) > 0 {
		out.InReplyTo = irt[0]
	}
	// Gmail's thread joins what the headers do not, as replies by subject.
	out.References = append(ids(h["references"]), store.GmailThread+m.ThreadID)
	typ, _, _ := mime.ParseMediaType(h["content-type"])
	out.Attached = strings.EqualFold(typ, "multipart/mixed")
	out.Kind = store.KindOf(out.From.Addr, out.ListUnsubscribe, h["list-id"], h["precedence"], h["auto-submitted"])
	if out.Kind == store.KindPerson {
		switch {
		case slices.Contains(m.LabelIDs, "CATEGORY_PROMOTIONS"), slices.Contains(m.LabelIDs, "CATEGORY_FORUMS"):
			out.Kind = store.KindBulk
		case slices.Contains(m.LabelIDs, "CATEGORY_UPDATES"), slices.Contains(m.LabelIDs, "CATEGORY_SOCIAL"):
			out.Kind = store.KindAutomated
		}
	}
	return out
}

// mailboxesOf are the mailboxes of a message of labels.
func mailboxesOf(boxes []store.Mailbox, labels []string) []store.Mailbox {
	var out []store.Mailbox
	for _, b := range boxes {
		switch {
		case b.Role == store.RoleAll:
			if !slices.Contains(labels, "TRASH") && !slices.Contains(labels, "SPAM") {
				out = append(out, b)
			}
		case slices.Contains(labels, b.Remote):
			out = append(out, b)
		}
	}
	return out
}

// place puts a message in the cache's mailboxes of its labels, and takes
// it out of the others. m is the message as a copy has it, or as read.
func (e *Engine) place(boxes []store.Mailbox, m store.Message, labels []string) error {
	want := mailboxesOf(boxes, labels)
	copies, err := e.cfg.Store.ByRemote(e.account(), m.Remote)
	if err != nil {
		return err
	}
	var add []store.Message
	for _, b := range want {
		if !slices.ContainsFunc(copies, func(c store.Message) bool { return c.Mailbox == b.ID }) {
			c := m
			c.ID, c.Mailbox, c.HasBody = 0, b.ID, false
			add = append(add, c)
		}
	}
	for _, c := range copies {
		if !slices.ContainsFunc(want, func(b store.Mailbox) bool { return b.ID == c.Mailbox }) {
			if err := e.cfg.Store.RemoveRemotes(e.account(), c.Mailbox, []string{m.Remote}); err != nil {
				return err
			}
		}
	}
	if err := e.cfg.Store.AddMessages(add); err != nil {
		return err
	}
	return e.cfg.Store.SetRemoteFlags(e.account(), map[string]store.Flags{m.Remote: flagsOf(labels)})
}

// read reads a message the cache lacks and places it.
func (e *Engine) read(ctx context.Context, boxes []store.Mailbox, id string) error {
	md, err := e.metadata(ctx, id)
	if backend.StatusOf(err) == http.StatusNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	return e.place(boxes, e.convert(md), md.LabelIDs)
}

// history brings the changes since a history ID into the cache, and
// returns the history ID it is in step with then.
func (e *Engine) history(ctx context.Context, boxes []store.Mailbox, since string) (string, error) {
	type ref struct {
		Message struct {
			ID       string    `json:"id"`
			LabelIDs *[]string `json:"labelIds"`
		} `json:"message"`
	}
	page := ""
	latest := since
	for {
		q := url.Values{"startHistoryId": {since}, "maxResults": {"500"}}
		if page != "" {
			q.Set("pageToken", page)
		}
		var resp struct {
			History []struct {
				Added   []ref `json:"messagesAdded"`
				Deleted []ref `json:"messagesDeleted"`
				LAdded  []ref `json:"labelsAdded"`
				LGone   []ref `json:"labelsRemoved"`
			} `json:"history"`
			NextPageToken string `json:"nextPageToken"`
			HistoryID     string `json:"historyId"`
		}
		if err := e.call(ctx, costHistory, backend.Request{Method: "GET", Path: "/history?" + q.Encode()}, &resp); err != nil {
			return since, err
		}
		latest = resp.HistoryID
		// The last state of each message the history touched.
		labels := map[string]*[]string{}
		var order []string
		deleted := map[string]bool{}
		for _, h := range resp.History {
			for _, list := range [][]ref{h.Added, h.LAdded, h.LGone} {
				for _, r := range list {
					if _, ok := labels[r.Message.ID]; !ok {
						order = append(order, r.Message.ID)
					}
					labels[r.Message.ID] = r.Message.LabelIDs
				}
			}
			for _, r := range h.Deleted {
				deleted[r.Message.ID] = true
			}
		}
		var gone []string
		for id := range deleted {
			gone = append(gone, id)
		}
		if err := e.cfg.Store.RemoveRemotes(e.account(), 0, gone); err != nil {
			return since, err
		}
		for _, id := range order {
			if deleted[id] {
				continue
			}
			copies, err := e.cfg.Store.ByRemote(e.account(), id)
			if err != nil {
				return since, err
			}
			// A record need not give the message's labels; without them,
			// it would be taken out of every mailbox. Read them then.
			if len(copies) == 0 || labels[id] == nil {
				err = e.read(ctx, boxes, id)
			} else {
				err = e.place(boxes, copies[0], *labels[id])
			}
			if err != nil {
				return since, err
			}
		}
		if resp.NextPageToken == "" {
			return latest, nil
		}
		page = resp.NextPageToken
	}
}

// backfill reads a round of the messages the first sync has not, the
// newest first.
func (e *Engine) backfill(ctx context.Context, boxes []store.Mailbox, c cursor) (cursor, error) {
	read := 0
	for read < backfillRound {
		q := url.Values{"maxResults": {"500"}, "includeSpamTrash": {"true"}}
		if c.Backfill != "" {
			q.Set("pageToken", c.Backfill)
		}
		var resp struct {
			Messages []struct {
				ID string `json:"id"`
			} `json:"messages"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := e.call(ctx, costList, backend.Request{Method: "GET", Path: "/messages?" + q.Encode()}, &resp); err != nil {
			return c, err
		}
		for _, m := range resp.Messages {
			copies, err := e.cfg.Store.ByRemote(e.account(), m.ID)
			if err != nil {
				return c, err
			}
			if len(copies) > 0 {
				continue
			}
			if err := e.read(ctx, boxes, m.ID); err != nil {
				return c, err
			}
			read++
		}
		if resp.NextPageToken == "" {
			c.Done, c.Backfill = true, ""
			return c, nil
		}
		// A page is read whole before the next, so the cursor names the
		// first page not done.
		c.Backfill = resp.NextPageToken
	}
	return c, nil
}

func (e *Engine) prefetch(ctx context.Context, boxes []store.Mailbox) {
	for _, b := range boxes {
		if b.Role != store.RoleInbox && b.Role != store.RoleSent {
			continue
		}
		msgs, err := e.cfg.Store.WithoutBodies(b.ID, time.Now().Add(-recent), 10)
		if err != nil {
			return
		}
		for _, m := range msgs {
			if err := e.FetchBody(ctx, m); err != nil {
				log.Printf("gmail %s: prefetch: %v", e.cfg.Account.Label(), err)
				return
			}
		}
	}
}

func (e *Engine) raw(ctx context.Context, m store.Message) ([]byte, error) {
	var resp struct {
		Raw string `json:"raw"`
	}
	if err := e.call(ctx, costGetRaw, backend.Request{Method: "GET", Path: "/messages/" + m.Remote + "?format=raw"}, &resp); err != nil {
		return nil, err
	}
	return base64.URLEncoding.DecodeString(padded(resp.Raw))
}

func padded(s string) string {
	if n := len(s) % 4; n != 0 {
		s += strings.Repeat("=", 4-n)
	}
	return s
}

func (e *Engine) FetchBody(ctx context.Context, m store.Message) error {
	raw, err := e.raw(ctx, m)
	if err != nil {
		return err
	}
	return backend.SaveRaw(e.cfg.Store, m, raw)
}

func (e *Engine) FetchRaw(ctx context.Context, m store.Message) ([]byte, error) { return e.raw(ctx, m) }

func (e *Engine) FetchPart(ctx context.Context, m store.Message, p mailmime.Part) ([]byte, error) {
	raw, err := e.raw(ctx, m)
	if err != nil {
		return nil, err
	}
	return backend.PartOf(raw, p)
}

// runOps makes the due ops with label changes.
func (e *Engine) runOps(ctx context.Context, boxes []store.Mailbox) error {
	ops, err := e.cfg.Store.DueOps(e.account(), time.Now())
	if err != nil || len(ops) == 0 {
		return err
	}
	byID := map[int64]store.Mailbox{}
	for _, b := range boxes {
		byID[b.ID] = b
	}
	for _, op := range ops {
		err := e.op(ctx, op, byID)
		status := backend.StatusOf(err)
		switch {
		case err == nil || (status == http.StatusNotFound && op.Kind != store.OpFlag):
			err = e.cfg.Store.FinishOps(e.account(), []store.Op{op}, true)
		case errors.Is(err, ErrNoExpunge) || errors.Is(err, backend.ErrMailboxGone) || (status >= 400 && status < 500 && status != http.StatusTooManyRequests):
			if e.cfg.Refused != nil {
				e.cfg.Refused(err)
			}
			err = e.cfg.Store.FinishOps(e.account(), []store.Op{op}, false)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) modify(ctx context.Context, id string, add, remove []string) error {
	return e.call(ctx, costModify, backend.Request{Method: "POST", Path: "/messages/" + id + "/modify",
		Body: map[string][]string{"addLabelIds": add, "removeLabelIds": remove}}, nil)
}

func (e *Engine) op(ctx context.Context, op store.Op, boxes map[int64]store.Mailbox) error {
	switch op.Kind {
	case store.OpFlag:
		label := map[store.Flags]string{store.Seen: "UNREAD", store.Flagged: "STARRED"}[op.Flag]
		if label == "" {
			return nil
		}
		// UNREAD is the absence of Seen.
		set := op.Set
		if op.Flag == store.Seen {
			set = !set
		}
		if set {
			return e.modify(ctx, op.Remote, []string{label}, nil)
		}
		return e.modify(ctx, op.Remote, nil, []string{label})
	case store.OpExpunge:
		return ErrNoExpunge
	}
	src, dest := boxes[op.Mailbox], boxes[op.Dest]
	if _, ok := boxes[op.Dest]; !ok {
		// Its label deleted meanwhile: the message would lose the one it
		// is in and gain none.
		return backend.ErrMailboxGone
	}
	path := "/messages/" + op.Remote
	switch {
	case dest.Role == store.RoleTrash:
		return e.call(ctx, costModify, backend.Request{Method: "POST", Path: path + "/trash"}, nil)
	case src.Role == store.RoleTrash:
		if err := e.call(ctx, costModify, backend.Request{Method: "POST", Path: path + "/untrash"}, nil); err != nil {
			return err
		}
		if dest.Remote != "" {
			return e.modify(ctx, op.Remote, []string{dest.Remote}, nil)
		}
		return nil
	case dest.Role == store.RoleJunk:
		return e.modify(ctx, op.Remote, []string{"SPAM"}, []string{"INBOX"})
	}
	var add, remove []string
	if dest.Remote != "" {
		add = []string{dest.Remote}
	}
	if src.Remote != "" {
		remove = []string{src.Remote}
	}
	if len(add) == 0 && len(remove) == 0 {
		return nil
	}
	return e.modify(ctx, op.Remote, add, remove)
}

// Send sends a message; Gmail keeps it in the sent mail.
func (e *Engine) Send(ctx context.Context, _ string, _ []string, _, copy []byte) error {
	// Gmail sends to the To, Cc and Bcc headers, so the copy with Bcc.
	err := e.call(ctx, costSend, backend.Request{Method: "POST", Path: "/messages/send", Body: e.message(copy)}, nil)
	if s := backend.StatusOf(err); s >= 400 && s < 500 && s != http.StatusTooManyRequests {
		return fmt.Errorf("%w: %v", backend.ErrPermanent, err)
	}
	if err == nil {
		e.Wake()
	}
	return err
}

func (e *Engine) KeepSent(context.Context, []byte) error { return nil }

// message is the API's message of raw, in the thread of the message it
// answers: Gmail files a message sent or saved through the API into a
// thread only when given its ID, whatever its headers say.
func (e *Engine) message(raw []byte) map[string]string {
	out := map[string]string{"raw": base64.URLEncoding.EncodeToString(raw)}
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return out
	}
	irt := ids(m.Header.Get("In-Reply-To"))
	if len(irt) == 0 {
		return out
	}
	key, err := e.cfg.Store.Reference(e.account(), irt[0], store.GmailThread)
	if err != nil {
		log.Printf("gmail: thread of %s: %v", irt[0], err)
	}
	if key != "" {
		out["threadId"] = strings.TrimPrefix(key, store.GmailThread)
	}
	return out
}

// drafts returns the IDs of the drafts of a Message-ID: the one Fumi
// saved, or those another client did. Gmail gives a draft saved through
// the API a Message-ID of its own, so a search does not find Fumi's.
func (e *Engine) drafts(ctx context.Context, messageID string) ([]string, error) {
	id, err := e.cfg.Store.RemoteDraft(e.account(), messageID)
	if err != nil {
		return nil, err
	}
	if id != "" {
		return []string{id}, nil
	}
	var resp struct {
		Drafts []struct {
			ID string `json:"id"`
		} `json:"drafts"`
	}
	q := url.Values{"q": {"rfc822msgid:" + messageID}}
	err = e.call(ctx, costList, backend.Request{Method: "GET", Path: "/drafts?" + q.Encode()}, &resp)
	var out []string
	for _, d := range resp.Drafts {
		out = append(out, d.ID)
	}
	return out, err
}

func (e *Engine) SaveDraft(ctx context.Context, messageID string, raw []byte) error {
	e.draftMu.Lock()
	defer e.draftMu.Unlock()
	old, err := e.drafts(ctx, messageID)
	if err != nil {
		return err
	}
	body := map[string]any{"message": e.message(raw)}
	var saved struct {
		ID      string `json:"id"`
		Message struct {
			ID string `json:"id"`
		} `json:"message"`
	}
	create := len(old) == 0
	if !create {
		err = e.call(ctx, costDraft, backend.Request{Method: "PUT", Path: "/drafts/" + old[0], Body: body}, &saved)
		// Sent or deleted in another client.
		create = backend.StatusOf(err) == http.StatusNotFound
	}
	if create {
		err = e.call(ctx, costDraft, backend.Request{Method: "POST", Path: "/drafts", Body: body}, &saved)
	}
	if err != nil {
		return err
	}
	if err := e.cfg.Store.SetRemoteDraft(e.account(), messageID, saved.ID, saved.Message.ID); err != nil {
		return err
	}
	for _, id := range old[min(1, len(old)):] {
		if err := e.deleteDraft(ctx, id); err != nil {
			return err
		}
	}
	e.Wake()
	return nil
}

func (e *Engine) deleteDraft(ctx context.Context, id string) error {
	err := e.call(ctx, costDraft, backend.Request{Method: "DELETE", Path: "/drafts/" + id}, nil)
	if backend.StatusOf(err) == http.StatusNotFound {
		return nil
	}
	return err
}

func (e *Engine) DiscardDraft(ctx context.Context, messageID string) error {
	e.draftMu.Lock()
	defer e.draftMu.Unlock()
	ids, err := e.drafts(ctx, messageID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := e.deleteDraft(ctx, id); err != nil {
			return err
		}
	}
	if err := e.cfg.Store.ForgetRemoteDraft(e.account(), messageID); err != nil {
		return err
	}
	e.Wake()
	return nil
}

// Email returns the address of the account an account's tokens are of.
func Email(ctx context.Context, client *http.Client, tokens oauth2.TokenSource, base string) (string, error) {
	if base == "" {
		base = DefaultBase
	}
	api := &backend.REST{HTTP: client, Tokens: tokens, Base: base}
	var p struct {
		Email string `json:"emailAddress"`
	}
	err := api.Do(ctx, backend.Request{Method: "GET", Path: "/profile"}, &p)
	return strings.ToLower(p.Email), err
}

// limiter spends quota units at no more than a rate.
type limiter struct {
	mu     sync.Mutex
	perSec float64
	burst  float64
	units  float64
	at     time.Time
}

func newLimiter(perMinute int) *limiter {
	r := float64(perMinute) / 60
	return &limiter{perSec: r, burst: r * 10, units: r * 10, at: time.Now()}
}

func (l *limiter) wait(ctx context.Context, cost int) error {
	l.mu.Lock()
	now := time.Now()
	l.units = min(l.burst, l.units+now.Sub(l.at).Seconds()*l.perSec)
	l.at = now
	l.units -= float64(cost)
	var d time.Duration
	if l.units < 0 {
		d = time.Duration(-l.units / l.perSec * float64(time.Second))
	}
	l.mu.Unlock()
	if d == 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
