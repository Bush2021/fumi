// Package graph keeps the cache of an Outlook.com or Microsoft 365 account
// in step with its mailbox through Microsoft Graph: its folders, the
// headers of every message by delta queries, bodies as MIME, and the ops
// the user queued.
package graph

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
)

const (
	// DefaultBase is Graph's URL.
	DefaultBase = "https://graph.microsoft.com/v1.0"
	pageSize    = 100
	// pollInbox and pollAll are how often the inbox and every folder are
	// synced: Graph tells of news only to a web server, which Fumi is not.
	pollInbox = time.Minute
	pollAll   = 5 * time.Minute
	// recent is how far back bodies of the inbox and the sent mail are
	// fetched before they are opened.
	recent = 30 * 24 * time.Hour
)

// selected are the properties of a message the sync reads.
const selected = "subject,from,toRecipients,ccRecipients,bccRecipients,replyTo,receivedDateTime,isRead,isDraft,flag,hasAttachments," +
	"internetMessageId,conversationId,bodyPreview,inferenceClassification,lastModifiedDateTime"

// Config is what an engine needs of its account.
type Config struct {
	Account config.Account
	Tokens  oauth2.TokenSource
	HTTP    *http.Client
	Base    string // DefaultBase unless a test's
	Store   *store.Store
	Metered func() bool
	Status  func(backend.Status)
	Refused func(error)
}

// Engine syncs one account.
type Engine struct {
	cfg  Config
	api  *backend.REST
	wake chan struct{}
	kick chan struct{}
	mu   sync.Mutex // one sync at a time, as ops and a wake may ask
	// ready tells a sync that came through since the last error: the
	// polls after it say nothing, rather than flashing "syncing".
	ready bool
	// sending is the Message-ID of the message being sent as a draft.
	sendingMu sync.Mutex
	sending   string
	// unsure has the drafts, by Message-ID, that may have been sent: Graph
	// did not answer. Only Send uses it, and the outbox sends one by one.
	unsure map[string]string
}

var _ backend.Engine = (*Engine)(nil)

func New(cfg Config) *Engine {
	if cfg.Base == "" {
		cfg.Base = DefaultBase
	}
	if cfg.HTTP == nil {
		cfg.HTTP = http.DefaultClient
	}
	api := &backend.REST{HTTP: cfg.HTTP, Tokens: cfg.Tokens, Base: cfg.Base,
		// IDs that stay the same as a message moves between folders.
		Header: http.Header{"Prefer": {`IdType="ImmutableId"`}}}
	return &Engine{cfg: cfg, api: api, wake: make(chan struct{}, 1), kick: make(chan struct{}, 1), unsure: map[string]string{}}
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

// Run syncs until ctx is done.
func (e *Engine) Run(ctx context.Context) {
	wait := 5 * time.Second
	lastAll := time.Time{}
	for ctx.Err() == nil {
		if !e.ready {
			e.status(backend.Connecting, nil)
		}
		all := time.Since(lastAll) >= pollAll
		err := e.syncOnce(ctx, all)
		if ctx.Err() != nil {
			return
		}
		next := pollInbox
		e.ready = err == nil
		switch {
		case errors.Is(err, backend.ErrAuth):
			e.status(backend.Failed, err)
			next = 24 * time.Hour
		case err != nil && backend.StatusOf(err) == 0:
			log.Printf("graph %s: %v", e.cfg.Account.Label(), err)
			e.status(backend.Offline, err)
			next = wait
			wait = min(wait*2, 5*time.Minute)
		case err != nil:
			log.Printf("graph %s: %v", e.cfg.Account.Label(), err)
			e.status(backend.Ready, nil)
		default:
			wait = 5 * time.Second
			if all {
				lastAll = time.Now()
			}
			e.status(backend.Ready, nil)
		}
		if due, ok := e.cfg.Store.NextOp(e.account()); ok && err == nil {
			next = min(next, max(time.Until(due), 0))
		}
		select {
		case <-ctx.Done():
			return
		case <-e.wake:
			lastAll = time.Time{}
		case <-e.kick:
		case <-time.After(next):
		}
	}
}

// syncOnce makes the due ops, then syncs the folders: every one when all,
// else the inbox and those the ops touched.
func (e *Engine) syncOnce(ctx context.Context, all bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	boxes, err := e.cfg.Store.Mailboxes(e.account())
	if err != nil {
		return err
	}
	if all || len(boxes) == 0 {
		if boxes, err = e.syncFolders(ctx); err != nil {
			return err
		}
	}
	touched, err := e.runOps(ctx, boxes)
	if err != nil {
		return err
	}
	if !e.ready {
		e.status(backend.Syncing, nil)
	}
	// The inbox first, as the user reads it first.
	for _, b := range ordered(boxes) {
		if b.NoSelect || !(all || b.Role == store.RoleInbox || touched[b.ID]) {
			continue
		}
		if err := e.syncFolder(ctx, b); err != nil {
			return err
		}
	}
	if e.cfg.Metered == nil || !e.cfg.Metered() {
		e.prefetch(ctx, boxes)
	}
	return nil
}

func ordered(boxes []store.Mailbox) []store.Mailbox {
	out := make([]store.Mailbox, 0, len(boxes))
	for _, b := range boxes {
		if b.Role == store.RoleInbox {
			out = append(out, b)
		}
	}
	for _, b := range boxes {
		if b.Role != store.RoleInbox {
			out = append(out, b)
		}
	}
	return out
}

type folder struct {
	ID               string `json:"id"`
	DisplayName      string `json:"displayName"`
	ChildFolderCount int    `json:"childFolderCount"`
}

// wellKnown are the folders of a role, by Graph's names for them.
var wellKnown = map[string]string{"inbox": store.RoleInbox, "sentitems": store.RoleSent, "drafts": store.RoleDrafts,
	"deleteditems": store.RoleTrash, "junkemail": store.RoleJunk, "archive": store.RoleArchive}

// hiddenFolders are folders of Outlook's own that are not mail to read.
var hiddenFolders = []string{"outbox", "conversationhistory", "syncissues", "searchfolders", "scheduled", "clutter"}

// syncFolders reads the account's folders into the cache.
func (e *Engine) syncFolders(ctx context.Context) ([]store.Mailbox, error) {
	roles := map[string]string{}
	skip := map[string]bool{}
	for name, role := range wellKnown {
		var f folder
		err := e.api.Do(ctx, backend.Request{Method: "GET", Path: "/me/mailFolders/" + name + "?$select=id"}, &f)
		if backend.StatusOf(err) == http.StatusNotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		roles[f.ID] = role
	}
	for _, name := range hiddenFolders {
		var f folder
		if err := e.api.Do(ctx, backend.Request{Method: "GET", Path: "/me/mailFolders/" + name + "?$select=id"}, &f); err == nil {
			skip[f.ID] = true
		} else if backend.StatusOf(err) == 0 {
			return nil, err
		}
	}
	var list []store.Mailbox
	var walk func(path, parent string) error
	walk = func(path, prefix string) error {
		next := path
		for next != "" {
			var page struct {
				Value    []folder `json:"value"`
				NextLink string   `json:"@odata.nextLink"`
			}
			if err := e.api.Do(ctx, backend.Request{Method: "GET", Path: next}, &page); err != nil {
				return err
			}
			next = page.NextLink
			for _, f := range page.Value {
				if skip[f.ID] {
					continue
				}
				name := prefix + f.DisplayName
				list = append(list, store.Mailbox{Name: name, Delim: "/", Role: roles[f.ID], Remote: f.ID})
				if f.ChildFolderCount > 0 {
					if err := walk("/me/mailFolders/"+f.ID+"/childFolders?$top=100&$select=id,displayName,childFolderCount", name+"/"); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	if err := walk("/me/mailFolders?$top=100&$select=id,displayName,childFolderCount", ""); err != nil {
		return nil, err
	}
	return e.cfg.Store.SetMailboxes(e.account(), list)
}

type recipient struct {
	EmailAddress struct {
		Name    string `json:"name"`
		Address string `json:"address"`
	} `json:"emailAddress"`
}

func (r recipient) address() store.Address {
	return store.Address{Name: strings.TrimSpace(r.EmailAddress.Name), Addr: strings.ToLower(r.EmailAddress.Address)}
}

func addresses(list []recipient) []store.Address {
	var out []store.Address
	for _, r := range list {
		out = append(out, r.address())
	}
	return out
}

type message struct {
	ID       string      `json:"id"`
	Subject  string      `json:"subject"`
	From     *recipient  `json:"from"`
	To       []recipient `json:"toRecipients"`
	Cc       []recipient `json:"ccRecipients"`
	Bcc      []recipient `json:"bccRecipients"`
	ReplyTo  []recipient `json:"replyTo"`
	Received time.Time   `json:"receivedDateTime"`
	Modified time.Time   `json:"lastModifiedDateTime"`
	IsRead   bool        `json:"isRead"`
	IsDraft  bool        `json:"isDraft"`
	Flag     struct {
		Status string `json:"flagStatus"`
	} `json:"flag"`
	HasAttachments          bool      `json:"hasAttachments"`
	InternetMessageID       string    `json:"internetMessageId"`
	ConversationID          string    `json:"conversationId"`
	BodyPreview             string    `json:"bodyPreview"`
	InferenceClassification string    `json:"inferenceClassification"`
	Removed                 *struct{} `json:"@removed"`
}

func (m message) flags() store.Flags {
	var f store.Flags
	if m.IsRead {
		f |= store.Seen
	}
	if m.Flag.Status == "flagged" {
		f |= store.Flagged
	}
	if m.IsDraft {
		f |= store.Draft
	}
	return f
}

// convert makes the cache's message of Graph's.
func (e *Engine) convert(b store.Mailbox, m message) store.Message {
	out := store.Message{Account: e.account(), Mailbox: b.ID, Remote: m.ID, Date: m.Received, Subject: m.Subject,
		MessageID: strings.Trim(m.InternetMessageID, "<> "), Flags: m.flags(), Snippet: strings.Join(strings.Fields(m.BodyPreview), " "),
		Attached: m.HasAttachments}
	if m.IsDraft && !m.Modified.IsZero() {
		// Outlook changes a draft in place: when it was saved tells
		// another client's changes from Fumi's copy.
		out.Date = m.Modified
	}
	if m.From != nil {
		out.From = m.From.address()
	}
	out.Recipients = store.Recipients{To: addresses(m.To), Cc: addresses(m.Cc), Bcc: addresses(m.Bcc), ReplyTo: addresses(m.ReplyTo)}
	// Graph does not give In-Reply-To and References in a delta, but the
	// conversation, which threads the messages as well.
	if m.ConversationID != "" {
		out.References = []string{store.GraphConversation + m.ConversationID}
	}
	out.Kind = store.KindOf(out.From.Addr, "", "", "", "")
	// Focused Inbox puts what is not from people in "other".
	if out.Kind == store.KindPerson && m.InferenceClassification == "other" {
		out.Kind = store.KindBulk
	}
	return out
}

// syncFolder brings a folder's changes into the cache with its delta
// query, from where the last one ended. Where the server forgot that, it
// lists the whole folder: the messages the cache has stay, with their
// bodies and the ops on them, and those not listed go.
func (e *Engine) syncFolder(ctx context.Context, b store.Mailbox) error {
	start := "/me/mailFolders/" + b.Remote + "/messages/delta?$select=" + url.QueryEscape(selected)
	next := cmp.Or(b.Cursor, start)
	known, err := e.cfg.Store.Remotes(b.ID)
	if err != nil {
		return err
	}
	// unlisted is set while the folder is listed again: what the cache had
	// of it and the server has not listed yet.
	var unlisted map[string]store.Flags
	for {
		var page struct {
			Value     []message `json:"value"`
			NextLink  string    `json:"@odata.nextLink"`
			DeltaLink string    `json:"@odata.deltaLink"`
		}
		err := e.api.Do(ctx, backend.Request{Method: "GET", Path: next,
			Header: http.Header{"Prefer": {fmt.Sprintf(`IdType="ImmutableId", odata.maxpagesize=%d`, pageSize)}}}, &page)
		if s := backend.StatusOf(err); unlisted == nil && (s == http.StatusGone || (s == http.StatusBadRequest && b.Cursor != "")) {
			unlisted = maps.Clone(known)
			next = start
			continue
		}
		if err != nil {
			return err
		}
		var add []store.Message
		flags := map[string]store.Flags{}
		var gone, edited []string
		for _, m := range page.Value {
			delete(unlisted, m.ID)
			switch _, ok := known[m.ID]; {
			case m.Removed != nil:
				gone = append(gone, m.ID)
				// It may come back, on a later page or in the list again.
				delete(known, m.ID)
			case e.isSending(m):
			case ok && m.IsDraft:
				// A draft edited in another client keeps its ID: read it
				// again, as its recipients and body may have changed.
				edited = append(edited, m.ID)
				add = append(add, e.convert(b, m))
			case ok:
				flags[m.ID] = m.flags()
			default:
				add = append(add, e.convert(b, m))
				known[m.ID] = m.flags()
			}
		}
		if err := e.cfg.Store.RemoveRemotes(e.account(), b.ID, edited); err != nil {
			return err
		}
		if err := e.cfg.Store.AddMessages(add); err != nil {
			return err
		}
		if err := e.cfg.Store.SetRemoteFlags(e.account(), flags); err != nil {
			return err
		}
		if err := e.cfg.Store.RemoveRemotes(e.account(), b.ID, gone); err != nil {
			return err
		}
		if unlisted != nil {
			if page.NextLink != "" {
				// Not kept as the cursor: listing on after a restart would
				// not know what was listed before it.
				next = page.NextLink
				continue
			}
			if err := e.cfg.Store.RemoveRemotes(e.account(), b.ID, slices.Collect(maps.Keys(unlisted))); err != nil {
				return err
			}
		}
		link := page.NextLink
		if link == "" {
			link = page.DeltaLink
		}
		// A next link resumes the first sync of a large folder after a
		// restart.
		if err := e.cfg.Store.SetCursor(b.ID, link); err != nil {
			return err
		}
		if page.NextLink == "" {
			return nil
		}
		next = page.NextLink
	}
}

// prefetch fetches the bodies of the recent mail of the inbox and the sent
// mail, a few each round.
func (e *Engine) prefetch(ctx context.Context, boxes []store.Mailbox) {
	for _, b := range boxes {
		if b.Role != store.RoleInbox && b.Role != store.RoleSent {
			continue
		}
		msgs, err := e.cfg.Store.WithoutBodies(b.ID, time.Now().Add(-recent), 25)
		if err != nil {
			return
		}
		for _, m := range msgs {
			if ctx.Err() != nil {
				return
			}
			if err := e.fetchBody(ctx, m); err != nil {
				log.Printf("graph %s: prefetch: %v", e.cfg.Account.Label(), err)
				return
			}
		}
	}
}

func (e *Engine) raw(ctx context.Context, m store.Message) ([]byte, error) {
	var raw []byte
	err := e.api.Do(ctx, backend.Request{Method: "GET", Path: "/me/messages/" + m.Remote + "/$value"}, &raw)
	return raw, err
}

func (e *Engine) fetchBody(ctx context.Context, m store.Message) error {
	raw, err := e.raw(ctx, m)
	if err != nil {
		return err
	}
	return backend.SaveRaw(e.cfg.Store, m, raw)
}

func (e *Engine) FetchBody(ctx context.Context, m store.Message) error { return e.fetchBody(ctx, m) }

func (e *Engine) FetchRaw(ctx context.Context, m store.Message) ([]byte, error) { return e.raw(ctx, m) }

func (e *Engine) FetchPart(ctx context.Context, m store.Message, p mailmime.Part) ([]byte, error) {
	raw, err := e.raw(ctx, m)
	if err != nil {
		return nil, err
	}
	return backend.PartOf(raw, p)
}

// runOps makes the due ops, and returns the folders they changed.
func (e *Engine) runOps(ctx context.Context, boxes []store.Mailbox) (map[int64]bool, error) {
	ops, err := e.cfg.Store.DueOps(e.account(), time.Now())
	if err != nil || len(ops) == 0 {
		return nil, err
	}
	remote := map[int64]string{}
	for _, b := range boxes {
		remote[b.ID] = b.Remote
	}
	touched := map[int64]bool{}
	for _, op := range ops {
		var req backend.Request
		path := "/me/messages/" + op.Remote
		switch op.Kind {
		case store.OpFlag:
			switch op.Flag {
			case store.Seen:
				req = backend.Request{Method: "PATCH", Path: path, Body: map[string]any{"isRead": op.Set}}
			case store.Flagged:
				status := "notFlagged"
				if op.Set {
					status = "flagged"
				}
				req = backend.Request{Method: "PATCH", Path: path, Body: map[string]any{"flag": map[string]string{"flagStatus": status}}}
			}
		case store.OpMove:
			if remote[op.Dest] == "" {
				// Its folder deleted meanwhile, which Graph would answer
				// as if the message were gone.
				if e.cfg.Refused != nil {
					e.cfg.Refused(backend.ErrMailboxGone)
				}
				if err := e.cfg.Store.FinishOps(e.account(), []store.Op{op}, false); err != nil {
					return nil, err
				}
				continue
			}
			req = backend.Request{Method: "POST", Path: path + "/move", Body: map[string]string{"destinationId": remote[op.Dest]}}
			touched[op.Dest] = true
		case store.OpExpunge:
			req = backend.Request{Method: "DELETE", Path: path}
		}
		touched[op.Mailbox] = true
		if req.Method == "" {
			// A flag Graph does not keep, as answered.
			if err := e.cfg.Store.FinishOps(e.account(), []store.Op{op}, true); err != nil {
				return nil, err
			}
			continue
		}
		err := e.api.Do(ctx, req, nil)
		status := backend.StatusOf(err)
		if status == http.StatusNotFound && op.Kind == store.OpMove && e.folderGone(ctx, remote[op.Dest]) {
			// Graph answers a move to a folder deleted meanwhile as if the
			// message were gone.
			err, status = backend.ErrMailboxGone, http.StatusConflict
		}
		switch {
		case err == nil || (status == http.StatusNotFound && op.Kind != store.OpFlag):
			err = e.cfg.Store.FinishOps(e.account(), []store.Op{op}, true)
		case status >= 400 && status < 500 && status != http.StatusTooManyRequests:
			if e.cfg.Refused != nil {
				e.cfg.Refused(err)
			}
			err = e.cfg.Store.FinishOps(e.account(), []store.Op{op}, false)
		}
		if err != nil {
			return touched, err
		}
	}
	return touched, nil
}

// folderGone tells a folder the server no longer has.
func (e *Engine) folderGone(ctx context.Context, id string) bool {
	err := e.api.Do(ctx, backend.Request{Method: "GET", Path: "/me/mailFolders/" + id + "?$select=id"}, nil)
	return backend.StatusOf(err) == http.StatusNotFound
}

// maxMIME is the size up to which a message goes to Graph whole. Graph
// takes requests of up to 4 MB, some mailboxes 3 MB, and MIME goes in
// base64.
const maxMIME = 3 << 20 / 4 * 3

// Send submits a message; Exchange keeps it in Sent Items. rcpt are the
// addresses in raw's To and Cc, and those of Bcc.
func (e *Engine) Send(ctx context.Context, _ string, rcpt []string, raw, _ []byte) error {
	hidden, err := bccOf(rcpt, raw)
	if err != nil {
		return fmt.Errorf("%w: %v", backend.ErrPermanent, err)
	}
	if len(hidden) > 0 || len(raw) > maxMIME {
		err = e.sendDraft(ctx, raw, hidden)
	} else {
		err = e.api.Do(ctx, mimeRequest("/me/sendMail", raw), nil)
	}
	if s := backend.StatusOf(err); s >= 400 && s < 500 && s != http.StatusTooManyRequests {
		return fmt.Errorf("%w: %v", backend.ErrPermanent, err)
	}
	if err == nil {
		e.Wake()
	}
	return err
}

func mimeRequest(path string, raw []byte) backend.Request {
	return backend.Request{Method: "POST", Path: path, Type: "text/plain", Body: []byte(base64.StdEncoding.EncodeToString(raw))}
}

// sendDraft sends a message sendMail cannot: a large one, or one with Bcc
// recipients. Graph does not document what it does with a Bcc header in
// MIME, whether it sends to those addresses or shows them to the others,
// so they go in bccRecipients, which a draft has and sendMail with MIME
// does not.
// https://learn.microsoft.com/graph/api/message-update
func (e *Engine) sendDraft(ctx context.Context, raw []byte, hidden []recipient) error {
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	mid := strings.Trim(m.Header.Get("Message-ID"), "<> ")
	// An earlier try that heard no answer may have sent the message.
	if id := e.unsure[mid]; id != "" {
		switch sent, err := e.wasSent(ctx, id); {
		case err != nil:
			return err
		case sent:
			delete(e.unsure, mid)
			return nil
		}
	}
	delete(e.unsure, mid)
	// What earlier tries left, also before a restart.
	old, err := e.drafts(ctx, mid)
	if err != nil {
		return err
	}
	for _, id := range old {
		e.dropDraft(ctx, id)
	}

	e.setSending(mid)
	defer e.setSending("")
	id, err := e.newDraft(ctx, raw, hidden)
	if err != nil {
		return err
	}
	err = e.api.Do(ctx, backend.Request{Method: "POST", Path: "/me/messages/" + id + "/send"}, nil)
	if err == nil {
		return nil
	}
	// No answer, or a server's error, does not say that it was not sent.
	switch sent, serr := e.wasSent(ctx, id); {
	case serr != nil:
		e.unsure[mid] = id
		return fmt.Errorf("send: %v", err)
	case sent:
		return nil
	}
	e.dropDraft(ctx, id)
	return err
}

// wasSent tells whether the message made as a draft has gone out: its ID
// stays the same in Sent Items. A deleted draft was not sent.
func (e *Engine) wasSent(ctx context.Context, id string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var m message
	err := e.api.Do(ctx, backend.Request{Method: "GET", Path: "/me/messages/" + id + "?$select=isDraft"}, &m)
	if backend.StatusOf(err) == http.StatusNotFound {
		return false, nil
	}
	return err == nil && !m.IsDraft, err
}

// setSending names the message whose draft is being sent, which the cache
// must not show as one to go on writing.
func (e *Engine) setSending(mid string) {
	e.sendingMu.Lock()
	defer e.sendingMu.Unlock()
	e.sending = mid
}

func (e *Engine) isSending(m message) bool {
	e.sendingMu.Lock()
	defer e.sendingMu.Unlock()
	return e.sending != "" && m.IsDraft && strings.Trim(m.InternetMessageID, "<> ") == e.sending
}

// newDraft makes a draft ready to send and returns its ID.
func (e *Engine) newDraft(ctx context.Context, raw []byte, hidden []recipient) (string, error) {
	var files []mailout.File
	if len(raw) > maxMIME {
		var err error
		if raw, files, err = mailout.Detach(raw); err != nil {
			return "", err
		}
	}
	var draft message
	if err := e.api.Do(ctx, mimeRequest("/me/messages", raw), &draft); err != nil {
		return "", err
	}
	path := "/me/messages/" + draft.ID
	var err error
	if len(hidden) > 0 {
		err = e.api.Do(ctx, backend.Request{Method: "PATCH", Path: path, Body: map[string]any{"bccRecipients": hidden}}, nil)
	}
	for _, f := range files {
		if err != nil {
			break
		}
		err = e.attach(ctx, path+"/attachments", f)
	}
	if err != nil {
		e.dropDraft(ctx, draft.ID)
		if backend.StatusOf(err) == http.StatusNotFound {
			// Deleted meanwhile: the next try makes another.
			err = fmt.Errorf("the draft is gone: %v", err)
		}
		return "", err
	}
	return draft.ID, nil
}

// dropDraft deletes a draft that was not completed or sent, also when ctx
// has ended.
func (e *Engine) dropDraft(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := e.api.Do(ctx, backend.Request{Method: "DELETE", Path: "/me/messages/" + id}, nil); err != nil && backend.StatusOf(err) != http.StatusNotFound {
		log.Printf("graph: drop a draft: %v", err)
	}
}

const (
	// uploadFrom is the size from which Graph takes a file only through an
	// upload session, and below which it refuses one.
	// https://learn.microsoft.com/graph/outlook-large-attachments
	uploadFrom = 3 << 20
	// uploadChunk is how much of a file goes in a request.
	uploadChunk = 3 << 20
)

// attach adds a file to the attachments at path.
func (e *Engine) attach(ctx context.Context, path string, f mailout.File) error {
	// A picture of a quoted message may have no name, which Graph requires.
	item := map[string]any{"name": cmp.Or(f.Name, f.ContentID, "attachment"), "contentType": f.Type}
	if f.ContentID != "" {
		item["isInline"], item["contentId"] = true, f.ContentID
	}
	if len(f.Data) < uploadFrom {
		small := maps.Clone(item)
		small["@odata.type"], small["contentBytes"] = "#microsoft.graph.fileAttachment", f.Data
		// Base64 can take one just under uploadFrom over what a request holds.
		if err := e.api.Do(ctx, backend.Request{Method: "POST", Path: path, Body: small}, nil); backend.StatusOf(err) != http.StatusRequestEntityTooLarge {
			return err
		}
	}
	item["attachmentType"], item["size"] = "file", len(f.Data)
	var session struct {
		URL string `json:"uploadUrl"`
	}
	if err := e.api.Do(ctx, backend.Request{Method: "POST", Path: path + "/createUploadSession", Body: map[string]any{"AttachmentItem": item}}, &session); err != nil {
		return err
	}
	for start := 0; start < len(f.Data); start += uploadChunk {
		end := min(start+uploadChunk, len(f.Data))
		if err := e.api.Do(ctx, backend.Request{Method: "PUT", Path: session.URL, Signed: true, Type: "application/octet-stream", Body: f.Data[start:end],
			Header: http.Header{"Content-Range": {fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(f.Data))}}}, nil); err != nil {
			return fmt.Errorf("upload: %w", err)
		}
	}
	return nil
}

// bccOf returns the recipients that raw's To and Cc do not name.
func bccOf(rcpt []string, raw []byte) ([]recipient, error) {
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	shown := map[string]bool{}
	for _, key := range []string{"To", "Cc"} {
		if strings.TrimSpace(m.Header.Get(key)) == "" {
			continue
		}
		list, err := m.Header.AddressList(key)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		for _, a := range list {
			shown[strings.ToLower(a.Address)] = true
		}
	}
	var out []recipient
	for _, addr := range rcpt {
		if !shown[strings.ToLower(addr)] {
			var r recipient
			r.EmailAddress.Address = addr
			out = append(out, r)
		}
	}
	return out, nil
}

func (e *Engine) KeepSent(context.Context, []byte) error { return nil }

// drafts returns the IDs of the copies of a draft in the Drafts folder.
func (e *Engine) drafts(ctx context.Context, messageID string) ([]string, error) {
	filter := "internetMessageId eq '" + strings.ReplaceAll("<"+messageID+">", "'", "''") + "'"
	var page struct {
		Value []message `json:"value"`
	}
	err := e.api.Do(ctx, backend.Request{Method: "GET", Path: "/me/mailFolders/drafts/messages?$select=id&$filter=" + url.QueryEscape(filter)}, &page)
	var ids []string
	for _, m := range page.Value {
		ids = append(ids, m.ID)
	}
	return ids, err
}

func (e *Engine) SaveDraft(ctx context.Context, messageID string, raw []byte) error {
	old, err := e.drafts(ctx, messageID)
	if err != nil {
		return err
	}
	if err := e.api.Do(ctx, mimeRequest("/me/messages", raw), nil); err != nil {
		return err
	}
	for _, id := range old {
		if err := e.api.Do(ctx, backend.Request{Method: "DELETE", Path: "/me/messages/" + id}, nil); err != nil && backend.StatusOf(err) != http.StatusNotFound {
			return err
		}
	}
	e.Wake()
	return nil
}

func (e *Engine) DiscardDraft(ctx context.Context, messageID string) error {
	ids, err := e.drafts(ctx, messageID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := e.api.Do(ctx, backend.Request{Method: "DELETE", Path: "/me/messages/" + id}, nil); err != nil && backend.StatusOf(err) != http.StatusNotFound {
			return err
		}
	}
	e.Wake()
	return nil
}

// Profile is who signed in.
type Profile struct {
	Name, Email string
}

// Me returns who an account's tokens are of.
func Me(ctx context.Context, client *http.Client, tokens oauth2.TokenSource, base string) (Profile, error) {
	if base == "" {
		base = DefaultBase
	}
	api := &backend.REST{HTTP: client, Tokens: tokens, Base: base}
	var me struct {
		DisplayName string `json:"displayName"`
		Mail        string `json:"mail"`
		UPN         string `json:"userPrincipalName"`
	}
	if err := api.Do(ctx, backend.Request{Method: "GET", Path: "/me?$select=displayName,mail,userPrincipalName"}, &me); err != nil {
		return Profile{}, err
	}
	email := me.Mail
	if email == "" {
		email = me.UPN
	}
	return Profile{Name: me.DisplayName, Email: strings.ToLower(email)}, nil
}
