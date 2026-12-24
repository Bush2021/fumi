package graph

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-message/mail"
	"golang.org/x/oauth2"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
)

type fmsg struct {
	id, folder, subject, from, conv, mid, mime string
	read, flagged, draft                       bool
	received                                   time.Time
	version                                    int
	bcc                                        []string
	files                                      []upload
}

// upload is a file attached to a draft beside its MIME.
type upload struct {
	Name     string `json:"name"`
	Type     string `json:"contentType"`
	CID      string `json:"contentId"`
	Inline   bool   `json:"isInline"`
	Size     int    `json:"size"`
	Data     []byte `json:"contentBytes"`
	complete bool
}

type removal struct {
	id, folder string
	version    int
}

// fake is the part of Graph the engine uses, over made-up mail.
type fake struct {
	t       *testing.T
	mu      sync.Mutex
	srv     *httptest.Server
	version int
	next    int
	folders []folderRec
	msgs    map[string]*fmsg
	removed []removal
	sent    []string
	mailed  []*fmsg // drafts sent
	refuse  string  // path ending whose calls are refused
	// lost makes the server send a draft and answer 504; unheard keeps
	// it from answering what became of the draft.
	lost, unheard bool
	busy          int    // chunks to answer 429 first
	forgot        int    // delta tokens before this version are gone
	between       func() // runs before a second page, whose link is gone then
	down          int    // delta pages answered before the server fails, 0 for never
}

type folderRec struct{ id, name, parent, wellKnown string }

func newFake(t *testing.T) *fake {
	f := &fake{t: t, msgs: map[string]*fmsg{}}
	f.folders = []folderRec{{"F-in", "Inbox", "", "inbox"}, {"F-sent", "Sent Items", "", "sentitems"}, {"F-dr", "Drafts", "", "drafts"},
		{"F-del", "Deleted Items", "", "deleteditems"}, {"F-junk", "Junk Email", "", "junkemail"}, {"F-arc", "Archive", "", "archive"},
		{"F-out", "Outbox", "", "outbox"}, {"F-proj", "Projects", "", ""}, {"F-fumi", "Fumi", "F-proj", ""}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) add(folder, subject, from, conv string, ago time.Duration) string {
	f.next++
	f.version++
	id := fmt.Sprintf("AAMk%03d", f.next)
	mid := fmt.Sprintf("<m%d@x>", f.next)
	mime := "From: " + from + "\r\nSubject: " + subject + "\r\nMessage-ID: " + mid + "\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n正文 " + subject + "\r\n"
	f.msgs[id] = &fmsg{id: id, folder: folder, subject: subject, from: from, conv: conv, mid: mid, mime: mime, received: time.Now().Add(-ago), version: f.version}
	return id
}

func (f *fake) touch(m *fmsg) {
	f.version++
	m.version = f.version
}

func (f *fake) remove(m *fmsg) {
	f.version++
	f.removed = append(f.removed, removal{m.id, m.folder, f.version})
}

func (f *fake) json(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (f *fake) folderJSON(r folderRec) map[string]any {
	n := 0
	for _, c := range f.folders {
		if c.parent == r.id {
			n++
		}
	}
	return map[string]any{"id": r.id, "displayName": r.name, "childFolderCount": n}
}

func (f *fake) msgJSON(m *fmsg) map[string]any {
	status := "notFlagged"
	if m.flagged {
		status = "flagged"
	}
	return map[string]any{"id": m.id, "subject": m.subject, "from": map[string]any{"emailAddress": map[string]string{"name": "", "address": m.from}},
		"toRecipients":     []any{map[string]any{"emailAddress": map[string]string{"name": "Me", "address": "me@outlook.com"}}},
		"receivedDateTime": m.received.UTC().Format(time.RFC3339), "isRead": m.read, "isDraft": m.draft, "flag": map[string]string{"flagStatus": status},
		"hasAttachments": false, "internetMessageId": m.mid, "conversationId": m.conv, "bodyPreview": "正文 " + m.subject, "inferenceClassification": "focused"}
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if rest, ok := strings.CutPrefix(r.URL.Path, "/upload/"); ok {
		if f.busy > 0 {
			f.busy--
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		id, n, _ := strings.Cut(rest, "/")
		i, _ := strconv.Atoi(n)
		u := &f.msgs[id].files[i]
		b, _ := io.ReadAll(r.Body)
		want := fmt.Sprintf("bytes %d-%d/%d", len(u.Data), len(u.Data)+len(b)-1, u.Size)
		if r.Header.Get("Authorization") != "" || r.Header.Get("Content-Range") != want {
			f.t.Errorf("upload with %v, want range %s", r.Header, want)
		}
		u.Data = append(u.Data, b...)
		u.complete = len(u.Data) == u.Size
		return
	}
	if r.Header.Get("Authorization") != "Bearer tok" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if !strings.Contains(r.Header.Get("Prefer"), "ImmutableId") && r.URL.Path != "/v1.0/me" {
		f.t.Errorf("%s %s without immutable IDs", r.Method, r.URL)
	}
	path := strings.TrimPrefix(r.URL.Path, "/v1.0")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	q := r.URL.Query()
	if f.refuse != "" && r.Method == "POST" && strings.HasSuffix(path, f.refuse) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if r.ContentLength > 4<<20 {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	switch {
	case r.Method == "GET" && len(parts) == 3 && parts[1] == "messages":
		m := f.msgs[parts[2]]
		if f.unheard {
			w.WriteHeader(http.StatusGatewayTimeout)
		} else if m == nil {
			w.WriteHeader(http.StatusNotFound)
		} else {
			f.json(w, f.msgJSON(m))
		}
	case r.Method == "POST" && len(parts) == 4 && parts[3] == "send":
		m := f.msgs[parts[2]]
		f.remove(m)
		m.folder, m.draft = "F-sent", false
		f.touch(m)
		f.mailed = append(f.mailed, m)
		if f.lost {
			f.lost = false
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	case r.Method == "POST" && len(parts) == 4 && parts[3] == "attachments":
		var u upload
		json.NewDecoder(r.Body).Decode(&u)
		if len(u.Data) >= 3<<20 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		u.complete = true
		m := f.msgs[parts[2]]
		m.files = append(m.files, u)
		w.WriteHeader(http.StatusCreated)
	case r.Method == "POST" && len(parts) == 5 && parts[4] == "createUploadSession":
		var body struct{ AttachmentItem upload }
		json.NewDecoder(r.Body).Decode(&body)
		if body.AttachmentItem.Size < 3<<20 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		m := f.msgs[parts[2]]
		m.files = append(m.files, body.AttachmentItem)
		w.WriteHeader(http.StatusCreated)
		f.json(w, map[string]string{"uploadUrl": fmt.Sprintf("%s/upload/%s/%d", f.srv.URL, m.id, len(m.files)-1)})
	case r.Method == "POST" && (path == "/me/mailFolders" || len(parts) == 4 && parts[3] == "childFolders"):
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		f.next++
		rec := folderRec{id: fmt.Sprintf("F-%d", f.next), name: body["displayName"]}
		if len(parts) == 4 {
			rec.parent = parts[2]
		}
		f.folders = append(f.folders, rec)
		f.json(w, f.folderJSON(rec))
	case (r.Method == "PATCH" || r.Method == "DELETE") && len(parts) == 3 && parts[1] == "mailFolders":
		i := slices.IndexFunc(f.folders, func(c folderRec) bool { return c.id == parts[2] })
		if i < 0 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == "PATCH" {
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			f.folders[i].name = body["displayName"]
			f.json(w, f.folderJSON(f.folders[i]))
			return
		}
		f.folders[i].parent = "F-del"
		w.WriteHeader(http.StatusNoContent)
	case r.Method == "GET" && path == "/me/messages":
		want := strings.Trim(q.Get("$search"), `"`)
		var out []any
		for _, m := range f.msgs {
			if strings.Contains(m.mime, want) {
				out = append(out, map[string]string{"id": m.id})
			}
		}
		f.json(w, map[string]any{"value": out})
	case r.Method == "GET" && path == "/me/mailFolders":
		var out []any
		for _, c := range f.folders {
			if c.parent == "" {
				out = append(out, f.folderJSON(c))
			}
		}
		f.json(w, map[string]any{"value": out})
	case r.Method == "GET" && len(parts) == 4 && parts[3] == "childFolders":
		var out []any
		for _, c := range f.folders {
			if c.parent == parts[2] {
				out = append(out, f.folderJSON(c))
			}
		}
		f.json(w, map[string]any{"value": out})
	case r.Method == "GET" && len(parts) == 3 && parts[1] == "mailFolders":
		for _, c := range f.folders {
			if c.wellKnown == parts[2] || c.id == parts[2] {
				f.json(w, f.folderJSON(c))
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	case r.Method == "GET" && len(parts) == 5 && parts[4] == "delta":
		f.delta(w, r, parts[2])
	case r.Method == "GET" && path == "/me/mailFolders/drafts/messages":
		want := strings.TrimSuffix(strings.TrimPrefix(q.Get("$filter"), "internetMessageId eq '"), "'")
		var out []any
		for _, m := range f.msgs {
			if m.folder == "F-dr" && m.mid == want {
				out = append(out, map[string]string{"id": m.id})
			}
		}
		f.json(w, map[string]any{"value": out})
	case r.Method == "GET" && len(parts) == 4 && parts[3] == "$value":
		m := f.msgs[parts[2]]
		if m == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		io.WriteString(w, m.mime)
	case r.Method == "PATCH" && len(parts) == 3:
		m := f.msgs[parts[2]]
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if v, ok := body["isRead"].(bool); ok {
			m.read = v
		}
		if fl, ok := body["flag"].(map[string]any); ok {
			m.flagged = fl["flagStatus"] == "flagged"
		}
		if list, ok := body["bccRecipients"].([]any); ok && m.draft {
			for _, r := range list {
				m.bcc = append(m.bcc, r.(map[string]any)["emailAddress"].(map[string]any)["address"].(string))
			}
		}
		f.touch(m)
		f.json(w, f.msgJSON(m))
	case r.Method == "POST" && len(parts) == 4 && parts[3] == "move":
		m := f.msgs[parts[2]]
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if !slices.ContainsFunc(f.folders, func(c folderRec) bool { return c.id == body["destinationId"] }) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.remove(m)
		m.folder = body["destinationId"]
		f.touch(m)
		f.json(w, f.msgJSON(m))
	case r.Method == "DELETE" && len(parts) == 3:
		m := f.msgs[parts[2]]
		if m == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.remove(m)
		delete(f.msgs, m.id)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == "POST" && (path == "/me/sendMail" || path == "/me/messages"):
		b, _ := io.ReadAll(r.Body)
		raw, err := base64.StdEncoding.DecodeString(string(b))
		if err != nil || r.Header.Get("Content-Type") != "text/plain" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		folder := "F-sent"
		if path == "/me/messages" {
			folder = "F-dr"
		}
		subject, mid := header(string(raw), "Subject"), header(string(raw), "Message-Id")
		id := f.add(folder, subject, "me@outlook.com", "c-new", 0)
		f.msgs[id].mid, f.msgs[id].mime, f.msgs[id].read, f.msgs[id].draft = mid, string(raw), true, folder == "F-dr"
		if folder == "F-sent" {
			f.sent = append(f.sent, string(raw))
			w.WriteHeader(http.StatusAccepted)
			return
		}
		f.json(w, f.msgJSON(f.msgs[id]))
	case r.Method == "GET" && path == "/me":
		f.json(w, map[string]string{"displayName": "Aki", "mail": "Me@Outlook.com"})
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotImplemented)
	}
}

func header(raw, name string) string {
	for line := range strings.SplitSeq(raw, "\r\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(k, name) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// delta pages a folder's changes since the token, as Graph does.
func (f *fake) delta(w http.ResponseWriter, r *http.Request, folder string) {
	q := r.URL.Query()
	since, _ := strconv.Atoi(q.Get("token"))
	skip, _ := strconv.Atoi(q.Get("skip"))
	if q.Get("token") != "" && since < f.forgot && q.Get("skip") == "" {
		w.WriteHeader(http.StatusGone)
		return
	}
	if f.between != nil && q.Get("skip") != "" {
		f.between()
		f.between = nil
		w.WriteHeader(http.StatusGone)
		return
	}
	if f.down > 0 {
		if f.down--; f.down == 0 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}
	if !strings.Contains(r.Header.Get("Prefer"), "odata.maxpagesize=") {
		f.t.Error("delta without a page size")
	}
	if q.Get("token") == "" && !strings.Contains(q.Get("$select"), "conversationId") {
		f.t.Errorf("delta select %q", q.Get("$select"))
	}
	var items []any
	ids := slices.Sorted(maps.Keys(f.msgs))
	for _, id := range ids {
		if m := f.msgs[id]; m.folder == folder && m.version > since {
			items = append(items, f.msgJSON(m))
		}
	}
	for _, rm := range f.removed {
		if rm.folder == folder && rm.version > since {
			items = append(items, map[string]any{"id": rm.id, "@removed": map[string]string{"reason": "deleted"}})
		}
	}
	const page = 2
	base := f.srv.URL + "/v1.0/me/mailFolders/" + folder + "/messages/delta?token=" + strconv.Itoa(since)
	out := map[string]any{}
	if skip+page < len(items) {
		out["value"] = items[skip : skip+page]
		out["@odata.nextLink"] = base + "&skip=" + strconv.Itoa(skip+page)
	} else {
		out["value"] = items[min(skip, len(items)):]
		out["@odata.deltaLink"] = f.srv.URL + "/v1.0/me/mailFolders/" + folder + "/messages/delta?token=" + strconv.Itoa(f.version)
	}
	f.json(w, out)
}

func newEngine(t *testing.T, f *fake) (*Engine, *store.Store) {
	st, err := store.Open(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := New(Config{Account: config.Account{ID: "o", Email: "me@outlook.com", Kind: config.KindGraph}, Tokens: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok"}),
		HTTP: f.srv.Client(), Base: f.srv.URL + "/v1.0", Store: st, Metered: func() bool { return true }})
	return e, st
}

func box(t *testing.T, st *store.Store, name string) store.Mailbox {
	t.Helper()
	boxes, _ := st.Mailboxes("o")
	for _, b := range boxes {
		if b.Name == name {
			return b
		}
	}
	t.Fatalf("no mailbox %q in %+v", name, boxes)
	return store.Mailbox{}
}

func subjects(t *testing.T, st *store.Store, b store.Mailbox) []string {
	t.Helper()
	threads, _ := st.Threads(b.ID)
	targets, _ := st.Targets("o", b.ID, threads)
	var out []string
	for _, tg := range targets {
		m, _, _ := st.Message(tg.ID)
		out = append(out, m.Subject)
	}
	return out
}

func TestSync(t *testing.T) {
	f := newFake(t)
	a := f.add("F-in", "周报", "lin@example.com", "c1", 3*time.Hour)
	f.add("F-in", "Re: 周报", "bo@example.com", "c1", time.Hour)
	f.add("F-in", "Lunch", "ada@example.com", "c2", 2*time.Hour)
	f.add("F-fumi", "Design", "mio@example.com", "c3", time.Hour)
	e, st := newEngine(t, f)
	ctx := context.Background()
	if err := e.syncOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	inbox := box(t, st, "Inbox")
	if inbox.Role != store.RoleInbox || box(t, st, "Archive").Role != store.RoleArchive || box(t, st, "Projects/Fumi").Remote != "F-fumi" {
		t.Errorf("folders %+v", inbox)
	}
	boxes, _ := st.Mailboxes("o")
	for _, b := range boxes {
		if b.Name == "Outbox" {
			t.Error("the outbox is listed")
		}
	}
	threads, _ := st.Threads(inbox.ID)
	if len(threads) != 2 {
		for _, s := range subjects(t, st, inbox) {
			t.Log(s)
		}
		all, _ := st.WithoutBodies(inbox.ID, time.Time{}, 100)
		for _, m := range all {
			t.Logf("%+v", m)
		}
		t.Fatalf("threads %v: the conversation does not join", threads)
	}
	if got := subjects(t, st, box(t, st, "Projects/Fumi")); len(got) != 1 || got[0] != "Design" {
		t.Errorf("subfolder %v", got)
	}

	// A poll after a sync that came through says nothing of syncing.
	var states []backend.State
	e.cfg.Status = func(s backend.Status) { states = append(states, s.State) }
	e.ready = true
	if err := e.syncOnce(ctx, true); err != nil || len(states) != 0 {
		t.Errorf("a quiet poll told %v (%v)", states, err)
	}

	// Changes on the server come with the next delta.
	f.mu.Lock()
	f.msgs[a].read = true
	f.touch(f.msgs[a])
	newID := f.add("F-in", "New", "zed@example.com", "c4", 0)
	f.mu.Unlock()
	if err := e.syncOnce(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, st, inbox); len(got) != 4 {
		t.Errorf("after delta %v", got)
	}
	ms, _ := st.ByRemote("o", a)
	if len(ms) != 1 || ms[0].Flags&store.Seen == 0 {
		t.Errorf("read on the server: %+v", ms)
	}

	// Ops: read, star, move to the archive.
	ms, _ = st.ByRemote("o", a)
	arc := box(t, st, "Archive")
	if _, err := st.Enqueue("o", []store.Op{{Message: ms[0].ID, Kind: store.OpFlag, Flag: store.Flagged, Set: true, Due: time.Now()},
		{Message: ms[0].ID, Kind: store.OpMove, Dest: arc.ID, Due: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if err := e.syncOnce(ctx, false); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	if m := f.msgs[a]; m.folder != "F-arc" || !m.flagged {
		t.Errorf("on the server %+v", m)
	}
	f.mu.Unlock()
	if got := subjects(t, st, arc); len(got) != 1 || got[0] != "周报" {
		t.Errorf("archive %v", got)
	}
	if got := subjects(t, st, inbox); len(got) != 3 {
		t.Errorf("inbox after the move %v", got)
	}

	// A folder renamed in Outlook keeps its mailbox; a move to one deleted
	// meanwhile is refused, and the message shows where it was.
	fumi := box(t, st, "Projects/Fumi")
	f.mu.Lock()
	for i := range f.folders {
		if f.folders[i].id == "F-proj" {
			f.folders[i].name = "Work"
		}
	}
	f.mu.Unlock()
	if err := e.syncOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	if renamed := box(t, st, "Work/Fumi"); renamed.ID != fumi.ID {
		t.Errorf("renamed folder: mailbox %d, was %d", renamed.ID, fumi.ID)
	}
	var refused error
	e.cfg.Refused = func(err error) { refused = err }
	news, _ := st.ByRemote("o", newID)
	st.Enqueue("o", []store.Op{{Message: news[0].ID, Kind: store.OpMove, Dest: fumi.ID, Due: time.Now()}})
	f.mu.Lock()
	f.folders = slices.DeleteFunc(f.folders, func(r folderRec) bool { return r.id == "F-fumi" })
	f.mu.Unlock()
	if err := e.syncOnce(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(refused, backend.ErrMailboxGone) {
		t.Errorf("move to a deleted folder: %v", refused)
	}
	if got := subjects(t, st, inbox); !slices.Contains(got, "New") {
		t.Errorf("inbox after a refused move %v", got)
	}

	// A body, as MIME.
	ms, _ = st.ByRemote("o", a)
	if err := e.FetchBody(ctx, ms[0]); err != nil {
		t.Fatal(err)
	}
	if b, ok, _ := st.Body(ms[0].ID); !ok || !strings.Contains(b.Text, "正文 周报") {
		t.Errorf("body %+v", b)
	}
}

func TestSendAndDrafts(t *testing.T) {
	f := newFake(t)
	e, _ := newEngine(t, f)
	ctx := context.Background()
	if err := e.syncOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	raw := []byte("From: me@outlook.com\r\nTo: Ada <A@x>\r\nSubject: hi\r\nMessage-ID: <s1@x>\r\n\r\nhello\r\n")
	if err := e.Send(ctx, "me@outlook.com", []string{"a@x"}, raw, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 1 || len(f.mailed) != 0 {
		t.Errorf("sent %q, %d drafts", f.sent, len(f.mailed))
	}
	draft := func(text string) []byte {
		return []byte("From: me@outlook.com\r\nSubject: d\r\nMessage-ID: <d1@x>\r\n\r\n" + text + "\r\n")
	}
	count := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		n := 0
		for _, m := range f.msgs {
			if m.folder == "F-dr" {
				n++
			}
		}
		return n
	}
	if err := e.SaveDraft(ctx, "d1@x", draft("one")); err != nil {
		t.Fatal(err)
	}
	if err := e.SaveDraft(ctx, "d1@x", draft("two")); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 1 {
		t.Errorf("%d drafts after two saves", n)
	}
	if err := e.DiscardDraft(ctx, "d1@x"); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 0 {
		t.Errorf("%d drafts after discarding", n)
	}
	p, err := Me(ctx, f.srv.Client(), oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok"}), f.srv.URL+"/v1.0")
	if err != nil || p.Email != "me@outlook.com" || p.Name != "Aki" {
		t.Errorf("me %+v %v", p, err)
	}
}

// The hidden recipients reach Graph as such, never in the message.
func TestSendBcc(t *testing.T) {
	f := newFake(t)
	e, _ := newEngine(t, f)
	ctx := context.Background()
	msg := mailout.Message{From: &mail.Address{Address: "me@outlook.com"}, To: []*mail.Address{{Name: "Ada", Address: "a@x.org"}},
		Bcc: []*mail.Address{{Address: "secret@x.org"}}, Subject: "hi", Text: "hello", HTML: "<p>hello</p>"}
	raw, _, err := mailout.Build(msg, false)
	if err != nil {
		t.Fatal(err)
	}
	kept, _, err := mailout.Build(msg, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Send(ctx, "me@outlook.com", msg.Recipients(), raw, kept); err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 0 || len(f.mailed) != 1 {
		t.Fatalf("sent %q, %d drafts", f.sent, len(f.mailed))
	}
	if m := f.mailed[0]; !slices.Equal(m.bcc, []string{"secret@x.org"}) || strings.Contains(m.mime, "secret") {
		t.Errorf("bcc %q in\n%s", m.bcc, m.mime)
	}
	// Without To and Cc, everyone is hidden.
	msg.To = nil
	if raw, _, err = mailout.Build(msg, false); err != nil {
		t.Fatal(err)
	}
	if err := e.Send(ctx, "me@outlook.com", msg.Recipients(), raw, nil); err != nil || len(f.mailed) != 2 {
		t.Errorf("only Bcc: %v, %d drafts sent", err, len(f.mailed))
	}
	// A refused one leaves no draft behind.
	f.refuse = "/send"
	if err := e.Send(ctx, "me@outlook.com", msg.Recipients(), raw, nil); !backend.Permanent(err) {
		t.Errorf("refused: %v", err)
	}
	for _, m := range f.msgs {
		if m.draft {
			t.Errorf("draft %s left", m.id)
		}
	}
}

// Graph takes no request over 4 MB: the files of a larger message go
// apart.
func TestLargeAttachments(t *testing.T) {
	f := newFake(t)
	e, _ := newEngine(t, f)
	ctx := context.Background()
	big, small, picture := bytes.Repeat([]byte("0123456789"), 800_000), []byte("notes"), bytes.Repeat([]byte("png"), 300_000)
	raw, _, err := mailout.Build(mailout.Message{From: &mail.Address{Address: "me@outlook.com"}, To: []*mail.Address{{Address: "a@x.org"}},
		Subject: "文件", Text: "正文", HTML: `<p>正文</p><img src="cid:p1">`, MessageID: "big@x.org",
		Inline:      []mailout.Inline{{ContentID: "p1", Name: "p.png", Type: "image/png", Data: picture}},
		Attachments: []mailout.Attachment{{Name: "视频.mp4", Type: "video/mp4", Data: big}, {Name: "n.txt", Type: "text/plain", Data: small}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	check := func(m *fmsg) {
		t.Helper()
		if len(m.files) != 3 {
			t.Fatalf("%d files", len(m.files))
		}
		p, v, n := m.files[0], m.files[1], m.files[2]
		if p.CID != "p1" || !p.Inline || p.Type != "image/png" || !bytes.Equal(p.Data, picture) {
			t.Errorf("picture %q %v %q, %d bytes", p.CID, p.Inline, p.Type, len(p.Data))
		}
		if v.Name != "视频.mp4" || v.Inline || !v.complete || !bytes.Equal(v.Data, big) {
			t.Errorf("video %q %v %v, %d bytes", v.Name, v.Inline, v.complete, len(v.Data))
		}
		if n.Name != "n.txt" || !bytes.Equal(n.Data, small) {
			t.Errorf("notes %q %q", n.Name, n.Data)
		}
		if s, err := mailmime.ParseRaw([]byte(m.mime)); err != nil || len(s.Structure.Attachments) != 0 || header(m.mime, "Message-Id") != "<big@x.org>" {
			t.Errorf("the rest %+v %v", s, err)
		}
	}
	f.busy = 1
	if err := e.Send(ctx, "me@outlook.com", []string{"a@x.org"}, raw, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.mailed) != 1 {
		t.Fatalf("%d drafts sent", len(f.mailed))
	}
	check(f.mailed[0])
	f.refuse = "/attachments"
	if err := e.Send(ctx, "me@outlook.com", []string{"a@x.org"}, raw, nil); !backend.Permanent(err) {
		t.Errorf("refused: %v", err)
	}
	for _, m := range f.msgs {
		if m.draft {
			t.Errorf("draft %s left", m.id)
		}
	}
}

// A message Graph sent without saying so is not sent again.
func TestSendUnanswered(t *testing.T) {
	raw := []byte("From: me@outlook.com\r\nTo: a@x\r\nSubject: hi\r\nMessage-ID: <s2@x>\r\n\r\nhello\r\n")
	rcpt := []string{"a@x", "secret@x"}
	for _, unheard := range []bool{false, true} {
		f := newFake(t)
		e, _ := newEngine(t, f)
		f.lost, f.unheard = true, unheard
		err := e.Send(context.Background(), "me@outlook.com", rcpt, raw, nil)
		if unheard {
			if err == nil || backend.Permanent(err) {
				t.Errorf("not known to be sent: %v", err)
			}
			f.unheard = false
			err = e.Send(context.Background(), "me@outlook.com", rcpt, raw, nil)
		}
		if err != nil || len(f.mailed) != 1 || len(f.msgs) != 1 {
			t.Errorf("unheard %v: %v, sent %d times, %d messages", unheard, err, len(f.mailed), len(f.msgs))
		}
	}
}

// The draft a message is sent as does not show as one to go on writing,
// and one left by a run before is not kept.
func TestSendingDraftHidden(t *testing.T) {
	f := newFake(t)
	old := f.add("F-dr", "hi", "me@outlook.com", "c1", time.Hour)
	f.msgs[old].draft, f.msgs[old].mid = true, "<s3@x>"
	e, st := newEngine(t, f)
	ctx := context.Background()
	e.setSending("s3@x")
	if err := e.syncOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, st, box(t, st, "Drafts")); len(got) != 0 {
		t.Errorf("drafts %q", got)
	}
	e.setSending("")
	raw := []byte("From: me@outlook.com\r\nTo: a@x\r\nSubject: hi\r\nMessage-ID: <s3@x>\r\n\r\nhello\r\n")
	if err := e.Send(ctx, "me@outlook.com", []string{"a@x", "secret@x"}, raw, nil); err != nil {
		t.Fatal(err)
	}
	if f.msgs[old] != nil || len(f.mailed) != 1 {
		t.Errorf("left %v, sent %d", f.msgs[old], len(f.mailed))
	}
	if err := e.syncOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, st, box(t, st, "Sent Items")); len(got) != 1 {
		t.Errorf("sent mail %q", got)
	}
}

func TestDraftEditedElsewhere(t *testing.T) {
	f := newFake(t)
	d := f.add("F-dr", "Plan", "me@outlook.com", "c9", time.Hour)
	f.msgs[d].draft = true
	e, st := newEngine(t, f)
	ctx := context.Background()
	if err := e.syncOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	ms, _ := st.ByRemote("o", d)
	if len(ms) != 1 {
		t.Fatalf("draft %+v", ms)
	}
	if err := e.FetchBody(ctx, ms[0]); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	m := f.msgs[d]
	m.subject = "Plan v2"
	m.mime = strings.Replace(m.mime, "Subject: Plan", "Subject: Plan v2", 1)
	f.touch(m)
	f.mu.Unlock()
	if err := e.syncOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	ms, _ = st.ByRemote("o", d)
	if len(ms) != 1 || ms[0].Subject != "Plan v2" || ms[0].HasBody {
		t.Errorf("draft after the edit %+v", ms)
	}
}

func TestFolders(t *testing.T) {
	f := newFake(t)
	f.add("F-fumi", "Design", "mio@example.com", "c3", time.Hour)
	e, st := newEngine(t, f)
	ctx := context.Background()
	if err := e.syncOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := e.CreateMailbox(ctx, box(t, st, "Projects").ID, "Old"); err != nil {
		t.Fatal(err)
	}
	box(t, st, "Projects/Old")
	if err := e.CreateMailbox(ctx, 0, "Travel"); err != nil {
		t.Fatal(err)
	}
	box(t, st, "Travel")
	if err := e.RenameMailbox(ctx, box(t, st, "Projects").ID, "Work"); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, st, box(t, st, "Work/Fumi")); !slices.Equal(got, []string{"Design"}) {
		t.Errorf("renamed %v", got)
	}
	// Deleted, Outlook keeps it in Deleted Items.
	if err := e.DeleteMailbox(ctx, box(t, st, "Travel").ID); err != nil {
		t.Fatal(err)
	}
	box(t, st, "Deleted Items/Travel")
}

func TestSearch(t *testing.T) {
	f := newFake(t)
	f.add("F-in", "周报", "lin@example.com", "c1", time.Hour)
	f.add("F-fumi", "Design", "mio@example.com", "c3", time.Hour)
	e, st := newEngine(t, f)
	ctx := context.Background()
	if err := e.syncOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	ids, err := e.Search(ctx, "Design")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 {
		t.Fatalf("ids %v", ids)
	}
	if m, _, _ := st.Message(ids[0]); m.Subject != "Design" {
		t.Errorf("found %+v", m)
	}
	for q, want := range map[string]string{
		"from:ada report is:unread": "from:ada report",
		`subject:"two words" x`:     `subject:\"two words\" x`,
		"is:starred":                "",
		"with:ada x":                "participants:ada x",
	} {
		if got := kql(q); got != want {
			t.Errorf("%q: %q, want %q", q, got, want)
		}
	}
}

// Where the server forgot how far the cache was, a folder is listed again
// and the messages the cache has stay, bodies, ops and all.
func TestDeltaGone(t *testing.T) {
	f := newFake(t)
	keep := f.add("F-in", "Keep", "lin@example.com", "c1", 5*time.Hour)
	read := f.add("F-in", "Read", "bo@example.com", "c2", 4*time.Hour)
	moved := f.add("F-in", "Moved", "ada@example.com", "c3", 3*time.Hour)
	deleted := f.add("F-in", "Deleted", "zed@example.com", "c4", 2*time.Hour)
	e, st := newEngine(t, f)
	ctx := context.Background()
	if err := e.syncOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	inbox := box(t, st, "Inbox")
	before, _ := st.ByRemote("o", keep)
	if err := e.FetchBody(ctx, before[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Enqueue("o", []store.Op{{Message: before[0].ID, Kind: store.OpFlag, Flag: store.Flagged, Set: true, Due: time.Now().Add(time.Hour)}}); err != nil {
		t.Fatal(err)
	}

	f.mu.Lock()
	f.msgs[read].read = true
	f.touch(f.msgs[read])
	f.msgs[moved].folder = "F-arc"
	f.touch(f.msgs[moved])
	delete(f.msgs, deleted)
	f.add("F-in", "Fresh", "mio@example.com", "c5", 0)
	f.version++
	f.forgot = f.version
	// The server fails partway through the list.
	f.down = 2
	f.mu.Unlock()
	if err := e.syncOnce(ctx, false); err == nil {
		t.Fatal("the failure went unseen")
	}
	if got := subjects(t, st, inbox); !slices.Contains(got, "Deleted") || !slices.Contains(got, "Keep") {
		t.Errorf("inbox after half a list %v", got)
	}
	if err := e.syncOnce(ctx, true); err != nil {
		t.Fatal(err)
	}

	got := subjects(t, st, inbox)
	slices.Sort(got)
	if !slices.Equal(got, []string{"Fresh", "Keep", "Read"}) {
		t.Errorf("inbox %v", got)
	}
	if got := subjects(t, st, box(t, st, "Archive")); !slices.Equal(got, []string{"Moved"}) {
		t.Errorf("archive %v", got)
	}
	after, _ := st.ByRemote("o", keep)
	if len(after) != 1 || after[0].ID != before[0].ID || after[0].Flags&store.Flagged == 0 {
		t.Fatalf("the message kept was %d, is %+v", before[0].ID, after)
	}
	if b, ok, _ := st.Body(after[0].ID); !ok || !strings.Contains(b.Text, "Keep") {
		t.Errorf("its body %+v %v", b, ok)
	}
	if ops, _ := st.DueOps("o", time.Now().Add(2*time.Hour)); len(ops) != 1 {
		t.Errorf("ops %+v", ops)
	}
	if ms, _ := st.ByRemote("o", read); len(ms) != 1 || ms[0].Flags&store.Seen == 0 {
		t.Errorf("read on the server %+v", ms)
	}

	// The next delta goes on from there.
	f.mu.Lock()
	f.add("F-in", "Later", "lin@example.com", "c6", 0)
	f.mu.Unlock()
	if err := e.syncOnce(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, st, inbox); len(got) != 4 {
		t.Errorf("inbox after %v", got)
	}
}

// A message gone on one page and back when the folder is listed again is
// added again.
func TestDeltaGoneBetweenPages(t *testing.T) {
	f := newFake(t)
	back := f.add("F-in", "Back", "lin@example.com", "c1", time.Hour)
	e, st := newEngine(t, f)
	ctx := context.Background()
	if err := e.syncOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	m := f.msgs[back]
	delete(f.msgs, back)
	f.remove(m)
	for i := range 3 {
		f.remove(&fmsg{id: fmt.Sprint("other", i), folder: "F-in"})
	}
	f.between = func() {
		f.touch(m)
		f.msgs[back] = m
		f.removed = nil
	}
	f.mu.Unlock()
	if err := e.syncOnce(ctx, false); err != nil {
		t.Fatal(err)
	}
	if f.between != nil {
		t.Fatal("there was no second page")
	}
	if got := subjects(t, st, box(t, st, "Inbox")); !slices.Equal(got, []string{"Back"}) {
		t.Errorf("inbox %v", got)
	}
}
