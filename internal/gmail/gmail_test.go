package gmail

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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

	"golang.org/x/oauth2"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
)

type gmsg struct {
	id, thread string
	labels     []string
	headers    map[string]string
	raw        string
	date       time.Time
}

type record struct {
	id   int
	kind string // messagesAdded, messagesDeleted, labelsAdded, labelsRemoved
	msg  string
}

// fake is the part of the Gmail API the engine uses, over made-up mail.
type fake struct {
	t       *testing.T
	mu      sync.Mutex
	srv     *httptest.Server
	msgs    map[string]*gmsg
	order   []string // newest first
	history []record
	hid     int
	next    int
	drafts  map[string]string // draft ID -> ID of its message
	sent    []string
	threads []string // the threadId of each message sent or draft saved
	units   int
	read    []string          // the messages whose metadata was read
	forgot  int               // the history before this ID is gone
	bare    bool              // history records without the messages' labels
	labels  map[string]string // the user's, by ID
}

func newFake(t *testing.T) *fake {
	f := &fake{t: t, msgs: map[string]*gmsg{}, drafts: map[string]string{}, hid: 100, labels: map[string]string{"Label_7": "Projects/Fumi"}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) add(thread, from, subject string, ago time.Duration, labels ...string) string {
	f.next++
	id := fmt.Sprintf("18c%05x", f.next)
	mid := fmt.Sprintf("<g%d@mail.gmail.com>", f.next)
	h := map[string]string{"From": from, "To": "me@gmail.com", "Subject": subject, "Message-ID": mid, "Content-Type": "text/plain; charset=UTF-8"}
	raw := "From: " + from + "\r\nTo: me@gmail.com\r\nSubject: " + subject + "\r\nMessage-ID: " + mid + "\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n正文 " + subject + "\r\n"
	f.msgs[id] = &gmsg{id: id, thread: thread, labels: labels, headers: h, raw: raw, date: time.Now().Add(-ago)}
	f.order = append([]string{id}, f.order...)
	f.record("messagesAdded", id)
	return id
}

func (f *fake) remove(id string) {
	delete(f.msgs, id)
	f.order = slices.DeleteFunc(f.order, func(o string) bool { return o == id })
	f.record("messagesDeleted", id)
}

func (f *fake) record(kind, id string) {
	f.hid++
	f.history = append(f.history, record{f.hid, kind, id})
}

func (f *fake) setLabels(id string, add, remove []string) {
	m := f.msgs[id]
	for _, l := range add {
		if !slices.Contains(m.labels, l) {
			m.labels = append(m.labels, l)
			f.record("labelsAdded", id)
		}
	}
	for _, l := range remove {
		if i := slices.Index(m.labels, l); i >= 0 {
			m.labels = slices.Delete(m.labels, i, i+1)
			f.record("labelsRemoved", id)
		}
	}
}

func (f *fake) json(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (f *fake) ref(id string) map[string]any {
	m := f.msgs[id]
	if m == nil {
		return map[string]any{"message": map[string]any{"id": id}}
	}
	if f.bare {
		return map[string]any{"message": map[string]any{"id": id, "threadId": m.thread}}
	}
	return map[string]any{"message": map[string]any{"id": id, "threadId": m.thread, "labelIds": m.labels}}
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer tok" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/gmail/v1/users/me")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	q := r.URL.Query()
	var body struct {
		Add     []string `json:"addLabelIds"`
		Remove  []string `json:"removeLabelIds"`
		Raw     string   `json:"raw"`
		Thread  string   `json:"threadId"`
		Name    string   `json:"name"`
		Message struct {
			Raw    string `json:"raw"`
			Thread string `json:"threadId"`
		} `json:"message"`
	}
	if r.Body != nil {
		json.NewDecoder(r.Body).Decode(&body)
	}
	switch {
	case r.Method == "GET" && path == "/labels":
		var out []any
		for _, id := range []string{"INBOX", "SENT", "DRAFT", "TRASH", "SPAM", "STARRED", "UNREAD", "IMPORTANT", "CATEGORY_PROMOTIONS"} {
			out = append(out, map[string]string{"id": id, "name": id, "type": "system"})
		}
		for id, name := range f.labels {
			out = append(out, map[string]string{"id": id, "name": name, "type": "user"})
		}
		f.json(w, map[string]any{"labels": out})
	case r.Method == "POST" && path == "/labels":
		f.next++
		id := fmt.Sprintf("Label_%d", 100+f.next)
		f.labels[id] = body.Name
		f.json(w, map[string]string{"id": id, "name": body.Name})
	case len(parts) == 2 && parts[0] == "labels":
		if _, ok := f.labels[parts[1]]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == "DELETE" {
			delete(f.labels, parts[1])
			for _, m := range f.msgs {
				m.labels = slices.DeleteFunc(m.labels, func(l string) bool { return l == parts[1] })
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		f.labels[parts[1]] = body.Name
		f.json(w, map[string]string{"id": parts[1], "name": body.Name})
	case path == "/profile":
		f.json(w, map[string]string{"emailAddress": "Me@Gmail.com", "historyId": strconv.Itoa(f.hid)})
	case r.Method == "GET" && path == "/messages":
		if want := q.Get("q"); want != "" {
			var out []any
			for _, id := range f.order {
				if m := f.msgs[id]; strings.Contains(m.raw, want) && !slices.Contains(m.labels, "TRASH") {
					out = append(out, map[string]string{"id": id, "threadId": m.thread})
				}
			}
			f.json(w, map[string]any{"messages": out})
			return
		}
		if q.Get("includeSpamTrash") != "true" {
			f.t.Error("list without the trash")
		}
		order := f.order
		if l := q.Get("labelIds"); l != "" {
			order = slices.DeleteFunc(slices.Clone(order), func(id string) bool { return !slices.Contains(f.msgs[id].labels, l) })
		}
		start, _ := strconv.Atoi(q.Get("pageToken"))
		end := min(start+2, len(order))
		var out []any
		for _, id := range order[start:end] {
			out = append(out, map[string]string{"id": id, "threadId": f.msgs[id].thread})
		}
		resp := map[string]any{"messages": out}
		if end < len(order) {
			resp["nextPageToken"] = strconv.Itoa(end)
		}
		f.json(w, resp)
	case r.Method == "GET" && len(parts) == 2 && parts[0] == "messages":
		m := f.msgs[parts[1]]
		if m == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch q.Get("format") {
		case "raw":
			f.units += 60
			f.json(w, map[string]string{"id": m.id, "raw": base64.RawURLEncoding.EncodeToString([]byte(m.raw))})
		case "metadata":
			f.units += 20
			f.read = append(f.read, m.id)
			var hs []any
			for _, name := range q["metadataHeaders"] {
				if v, ok := m.headers[name]; ok {
					hs = append(hs, map[string]string{"name": name, "value": v})
				}
			}
			f.json(w, map[string]any{"id": m.id, "threadId": m.thread, "labelIds": m.labels, "snippet": "正文 " + m.headers["Subject"],
				"internalDate": strconv.FormatInt(m.date.UnixMilli(), 10), "sizeEstimate": len(m.raw), "payload": map[string]any{"headers": hs}})
		default:
			f.t.Errorf("format %q", q.Get("format"))
		}
	case r.Method == "POST" && len(parts) == 3 && parts[2] == "modify":
		f.setLabels(parts[1], body.Add, body.Remove)
		f.json(w, map[string]string{"id": parts[1]})
	case r.Method == "POST" && len(parts) == 3 && parts[2] == "trash":
		f.setLabels(parts[1], []string{"TRASH"}, []string{"INBOX"})
		f.json(w, map[string]string{"id": parts[1]})
	case r.Method == "POST" && len(parts) == 3 && parts[2] == "untrash":
		f.setLabels(parts[1], nil, []string{"TRASH"})
		f.json(w, map[string]string{"id": parts[1]})
	case path == "/history":
		since, _ := strconv.Atoi(q.Get("startHistoryId"))
		if since < f.forgot {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var out []any
		for _, rec := range f.history {
			if rec.id > since {
				out = append(out, map[string]any{"id": strconv.Itoa(rec.id), rec.kind: []any{f.ref(rec.msg)}})
			}
		}
		f.json(w, map[string]any{"history": out, "historyId": strconv.Itoa(f.hid)})
	case path == "/messages/send":
		raw, _ := base64.URLEncoding.DecodeString(body.Raw)
		f.sent = append(f.sent, string(raw))
		f.threads = append(f.threads, body.Thread)
		id := f.add("t-sent", "me@gmail.com", "sent", 0, "SENT")
		f.json(w, map[string]string{"id": id})
	case r.Method == "GET" && path == "/drafts":
		want := "<" + strings.TrimPrefix(q.Get("q"), "rfc822msgid:") + ">"
		var out []any
		for d, id := range f.drafts {
			if f.msgs[id].headers["Message-ID"] == want {
				out = append(out, map[string]string{"id": d})
			}
		}
		f.json(w, map[string]any{"drafts": out})
	case r.Method == "POST" && path == "/drafts", r.Method == "PUT" && len(parts) == 2 && parts[0] == "drafts":
		d := "r" + strconv.Itoa(f.next+1)
		if r.Method == "PUT" {
			d = parts[1]
			if f.drafts[d] == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			f.remove(f.drafts[d])
		}
		// As Gmail does, each save makes a new message, with a Message-ID
		// of Gmail's in place of the one given.
		thread := body.Message.Thread
		if thread == "" {
			thread = "t-" + d
		}
		id := f.add(thread, "me@gmail.com", "draft", 0, "DRAFT")
		f.drafts[d] = id
		f.threads = append(f.threads, body.Message.Thread)
		f.json(w, map[string]any{"id": d, "message": map[string]string{"id": id}})
	case r.Method == "DELETE" && len(parts) == 2 && parts[0] == "drafts":
		if f.drafts[parts[1]] == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.remove(f.drafts[parts[1]])
		delete(f.drafts, parts[1])
		w.WriteHeader(http.StatusNoContent)
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotImplemented)
	}
}

func newEngine(t *testing.T, f *fake) (*Engine, *store.Store) {
	st, err := store.Open(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := New(Config{Account: config.Account{ID: "g", Email: "me@gmail.com", Kind: config.KindGmail}, Tokens: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok"}),
		HTTP: f.srv.Client(), Base: f.srv.URL + "/gmail/v1/users/me", Store: st, Metered: func() bool { return true }, PerMinute: 600000})
	return e, st
}

func box(t *testing.T, st *store.Store, role, name string) store.Mailbox {
	t.Helper()
	boxes, _ := st.Mailboxes("g")
	for _, b := range boxes {
		if (role != "" && b.Role == role) || (name != "" && b.Name == name) {
			return b
		}
	}
	t.Fatalf("no mailbox %q %q in %+v", role, name, boxes)
	return store.Mailbox{}
}

func subjects(st *store.Store, b store.Mailbox) []string {
	threads, _ := st.Threads(b.ID)
	targets, _ := st.Targets("g", b.ID, threads)
	var out []string
	for _, tg := range targets {
		m, _, _ := st.Message(tg.ID)
		out = append(out, m.Subject)
	}
	slices.Sort(out)
	return out
}

func sync1(t *testing.T, e *Engine) {
	t.Helper()
	for range 10 {
		more, err := e.syncOnce(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			return
		}
	}
	t.Fatal("the first sync never ends")
}

func TestSync(t *testing.T) {
	f := newFake(t)
	a := f.add("t1", "Lin <lin@example.com>", "周报", 3*time.Hour, "INBOX", "UNREAD")
	f.add("t1", "Bo <bo@example.com>", "Re: 周报", 2*time.Hour, "INBOX", "Label_7", "STARRED")
	sale := f.add("t2", "Shop <news@shop.example>", "Sale", time.Hour, "INBOX", "CATEGORY_PROMOTIONS")
	f.add("t3", "Old <old@example.com>", "Gone", 5*time.Hour, "TRASH")
	f.add("t4", "Me <me@gmail.com>", "Archived", 6*time.Hour)
	e, st := newEngine(t, f)
	sync1(t, e)

	inbox, all := box(t, st, store.RoleInbox, ""), box(t, st, store.RoleAll, "")
	if got := subjects(st, inbox); !slices.Equal(got, []string{"Re: 周报", "Sale", "周报"}) {
		t.Errorf("inbox %v", got)
	}
	if got := subjects(st, all); !slices.Equal(got, []string{"Archived", "Re: 周报", "Sale", "周报"}) {
		t.Errorf("all %v", got)
	}
	if got := subjects(st, box(t, st, store.RoleTrash, "")); !slices.Equal(got, []string{"Gone"}) {
		t.Errorf("trash %v", got)
	}
	if got := subjects(st, box(t, st, "", "Projects/Fumi")); !slices.Equal(got, []string{"Re: 周报"}) {
		t.Errorf("label %v", got)
	}
	if threads, _ := st.Threads(inbox.ID); len(threads) != 2 {
		t.Errorf("threads %v", threads)
	}
	ms, _ := st.ByRemote("g", a)
	if len(ms) != 2 || ms[0].Flags&store.Seen != 0 || ms[0].From.Name != "Lin" {
		t.Errorf("周报 %+v", ms)
	}
	if ms, _ := st.ByRemote("g", sale); len(ms) == 0 || ms[0].Kind != store.KindBulk {
		t.Errorf("promotion %+v", ms)
	}

	// News: a new message, and one archived in Gmail.
	f.mu.Lock()
	lunchID := f.add("t5", "Ada <ada@example.com>", "Lunch", 0, "INBOX", "UNREAD")
	f.setLabels(sale, nil, []string{"INBOX"})
	f.mu.Unlock()
	sync1(t, e)
	if got := subjects(st, inbox); !slices.Equal(got, []string{"Lunch", "Re: 周报", "周报"}) {
		t.Errorf("inbox after news %v", got)
	}

	// Ops: read, archive, delete, delete for good.
	ms, _ = st.ByRemote("g", a)
	var inInbox store.Message
	for _, m := range ms {
		if m.Mailbox == inbox.ID {
			inInbox = m
		}
	}
	var refused error
	e.cfg.Refused = func(err error) { refused = err }
	if _, err := st.Enqueue("g", []store.Op{{Message: inInbox.ID, Kind: store.OpFlag, Flag: store.Seen, Set: true, Due: time.Now()},
		{Message: inInbox.ID, Kind: store.OpMove, Dest: all.ID, Due: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	sync1(t, e)
	f.mu.Lock()
	if l := f.msgs[a].labels; slices.Contains(l, "INBOX") || slices.Contains(l, "UNREAD") {
		t.Errorf("labels after read and archive %v", l)
	}
	f.mu.Unlock()
	if got := subjects(st, inbox); !slices.Equal(got, []string{"Lunch", "Re: 周报"}) {
		t.Errorf("inbox after archive %v", got)
	}
	trash := box(t, st, store.RoleTrash, "")
	gone, _ := st.ByRemote("g", f.order[len(f.order)-4])
	if len(gone) == 0 || gone[0].Mailbox != trash.ID {
		t.Fatalf("the trash's message %+v", gone)
	}
	st.Enqueue("g", []store.Op{{Message: gone[0].ID, Kind: store.OpExpunge, Due: time.Now()}})
	sync1(t, e)
	if !errors.Is(refused, ErrNoExpunge) {
		t.Errorf("expunge: %v", refused)
	}
	if got := subjects(st, trash); !slices.Equal(got, []string{"Gone"}) {
		t.Errorf("trash after a refused expunge %v", got)
	}

	// A label renamed in Gmail keeps its mailbox; a move to one deleted
	// meanwhile is refused, and the message shows where it was.
	proj := box(t, st, "", "Projects/Fumi")
	f.mu.Lock()
	f.labels["Label_7"] = "Projects/Fumi 2"
	f.mu.Unlock()
	sync1(t, e)
	if renamed := box(t, st, "", "Projects/Fumi 2"); renamed.ID != proj.ID {
		t.Errorf("renamed label: mailbox %d, was %d", renamed.ID, proj.ID)
	}
	lunch, _ := st.ByRemote("g", lunchID)
	var lunchIn store.Message
	for _, m := range lunch {
		if m.Mailbox == inbox.ID {
			lunchIn = m
		}
	}
	if lunchIn.ID == 0 {
		t.Fatalf("no Lunch in the inbox: %+v", lunch)
	}
	st.Enqueue("g", []store.Op{{Message: lunchIn.ID, Kind: store.OpMove, Dest: proj.ID, Due: time.Now()}})
	f.mu.Lock()
	delete(f.labels, "Label_7")
	f.mu.Unlock()
	refused = nil
	sync1(t, e)
	if !errors.Is(refused, backend.ErrMailboxGone) {
		t.Errorf("move to a deleted label: %v", refused)
	}
	if got := subjects(st, inbox); !slices.Contains(got, "Lunch") {
		t.Errorf("inbox after a refused move %v", got)
	}

	// A body.
	ms, _ = st.ByRemote("g", a)
	if err := e.FetchBody(context.Background(), ms[0]); err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if b, ok, _ := st.Body(m.ID); !ok || !strings.Contains(b.Text, "正文 周报") {
			t.Errorf("body of the copy in %d: %+v", m.Mailbox, b)
		}
	}
}

func TestSendAndDrafts(t *testing.T) {
	f := newFake(t)
	e, _ := newEngine(t, f)
	ctx := context.Background()
	copy := []byte("From: me@gmail.com\r\nTo: a@x\r\nBcc: secret@x\r\nSubject: hi\r\n\r\nhello\r\n")
	if err := e.Send(ctx, "me@gmail.com", nil, nil, copy); err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 1 || !strings.Contains(f.sent[0], "Bcc: secret@x") {
		t.Errorf("sent %q", f.sent)
	}
	draft := []byte("From: me@gmail.com\r\nSubject: d\r\nMessage-ID: <d1@x>\r\n\r\none\r\n")
	for range 2 {
		if err := e.SaveDraft(ctx, "d1@x", draft); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.drafts) != 1 {
		t.Errorf("drafts %v", f.drafts)
	}
	if err := e.DiscardDraft(ctx, "d1@x"); err != nil {
		t.Fatal(err)
	}
	if len(f.drafts) != 0 {
		t.Errorf("drafts after discarding %v", f.drafts)
	}
	if got, err := Email(ctx, f.srv.Client(), oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok"}), f.srv.URL+"/gmail/v1/users/me"); err != nil || got != "me@gmail.com" {
		t.Errorf("email %q %v", got, err)
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter(600) // 10 a second, 100 at once
	start := time.Now()
	for range 6 {
		l.wait(context.Background(), 20)
	}
	if d := time.Since(start); d < 1500*time.Millisecond || d > 3*time.Second {
		t.Errorf("120 units at 10 a second after a burst of 100 took %v", d)
	}
}

func TestHistoryWithoutLabels(t *testing.T) {
	f := newFake(t)
	a := f.add("t1", "Lin <lin@example.com>", "周报", time.Hour, "INBOX", "UNREAD")
	e, st := newEngine(t, f)
	sync1(t, e)
	f.mu.Lock()
	f.bare = true
	f.setLabels(a, nil, []string{"UNREAD"})
	f.mu.Unlock()
	sync1(t, e)
	inbox := box(t, st, store.RoleInbox, "")
	if got := subjects(st, inbox); !slices.Equal(got, []string{"周报"}) {
		t.Errorf("inbox %v", got)
	}
	if ms, _ := st.ByRemote("g", a); len(ms) == 0 || ms[0].Flags&store.Seen == 0 {
		t.Errorf("read in Gmail: %+v", ms)
	}
}

func TestLabels(t *testing.T) {
	f := newFake(t)
	f.add("t1", "Bo <bo@example.com>", "Design", time.Hour, "INBOX", "Label_7")
	e, st := newEngine(t, f)
	sync1(t, e)
	ctx := context.Background()
	proj := box(t, st, "", "Projects/Fumi")
	if err := e.CreateMailbox(ctx, proj.ID, "Old"); err != nil {
		t.Fatal(err)
	}
	if err := e.CreateMailbox(ctx, 0, "Travel"); err != nil {
		t.Fatal(err)
	}
	box(t, st, "", "Projects/Fumi/Old")
	box(t, st, "", "Travel")
	if err := e.CreateMailbox(ctx, box(t, st, store.RoleInbox, "").ID, "x"); err == nil {
		t.Error("a label made inside the inbox")
	}
	// Renamed with what is inside it, keeping its messages.
	if err := e.RenameMailbox(ctx, proj.ID, "Fumi 2"); err != nil {
		t.Fatal(err)
	}
	if got := subjects(st, box(t, st, "", "Projects/Fumi 2")); !slices.Equal(got, []string{"Design"}) {
		t.Errorf("renamed %v", got)
	}
	if !slices.Contains(slices.Collect(maps.Values(f.labels)), "Projects/Fumi 2/Old") {
		t.Errorf("labels %v", f.labels)
	}
	if err := e.DeleteMailbox(ctx, box(t, st, "", "Projects/Fumi 2").ID); err != nil {
		t.Fatal(err)
	}
	if len(f.labels) != 1 {
		t.Errorf("labels %v", f.labels)
	}
	boxes, _ := st.Mailboxes("g")
	if slices.ContainsFunc(boxes, func(b store.Mailbox) bool { return strings.HasPrefix(b.Name, "Projects") }) {
		t.Errorf("boxes %+v", boxes)
	}
	if got := subjects(st, box(t, st, store.RoleAll, "")); !slices.Equal(got, []string{"Design"}) {
		t.Errorf("the message went with its label: %v", got)
	}
}

func TestSearch(t *testing.T) {
	f := newFake(t)
	f.add("t1", "Lin <lin@example.com>", "周报", 3*time.Hour, "INBOX")
	e, st := newEngine(t, f)
	sync1(t, e)
	// One the first sync has not read yet.
	f.add("t2", "Bo <bo@example.com>", "Contract", time.Hour, "Label_7")
	f.add("t3", "Cy <cy@example.com>", "正文 Old", time.Hour, "TRASH")
	ids, err := e.Search(context.Background(), "正文")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, id := range ids {
		m, _, _ := st.Message(id)
		got = append(got, m.Subject)
	}
	slices.Sort(got)
	// Each copy: Contract is in its label and in All Mail.
	if !slices.Equal(got, []string{"Contract", "Contract", "周报", "周报"}) {
		t.Errorf("found %v", got)
	}
}

func TestReplyStaysInThread(t *testing.T) {
	f := newFake(t)
	f.add("t-1", "bo@x", "周报", time.Hour, "INBOX")
	e, _ := newEngine(t, f)
	sync1(t, e)
	ctx := context.Background()
	reply := []byte("From: me@gmail.com\r\nTo: bo@x\r\nSubject: Re: 周报\r\nMessage-ID: <r1@x>\r\nIn-Reply-To: <g1@mail.gmail.com>\r\n" +
		"References: <g1@mail.gmail.com>\r\n\r\nok\r\n")
	if err := e.Send(ctx, "me@gmail.com", nil, nil, reply); err != nil {
		t.Fatal(err)
	}
	if err := e.SaveDraft(ctx, "r1@x", reply); err != nil {
		t.Fatal(err)
	}
	other := []byte("From: me@gmail.com\r\nTo: bo@x\r\nSubject: new\r\n\r\nhi\r\n")
	if err := e.Send(ctx, "me@gmail.com", nil, nil, other); err != nil {
		t.Fatal(err)
	}
	if want := []string{"t-1", "t-1", ""}; !slices.Equal(f.threads, want) {
		t.Errorf("threads %q, want %q", f.threads, want)
	}
}

func TestWithTerms(t *testing.T) {
	for q, want := range map[string]string{
		"with:ada report":                       "{from:ada to:ada cc:ada} report",
		"-with:bo (x OR With:cy)":               "-{from:bo to:bo cc:bo} (x OR {from:cy to:cy cc:cy})",
		`with:"Ada L" x`:                        `{from:"Ada L" to:"Ada L" cc:"Ada L"} x`,
		`subject:"chat with:ada today" with:bo`: `subject:"chat with:ada today" {from:bo to:bo cc:bo}`,
		"notwith:ada with: subject":             "notwith:ada with: subject",
	} {
		if got := withTerms(q); got != want {
			t.Errorf("%q: %q, want %q", q, got, want)
		}
	}
}

func TestDraftSavedAgain(t *testing.T) {
	f := newFake(t)
	e, st := newEngine(t, f)
	sync1(t, e)
	ctx := context.Background()
	raw := []byte("From: me@gmail.com\r\nSubject: d\r\nMessage-ID: <d1@x>\r\n\r\none\r\n")
	save := func(messageID string) {
		t.Helper()
		if err := e.SaveDraft(ctx, messageID, raw); err != nil {
			t.Fatal(err)
		}
	}
	// check wants one draft on the server and in the cache, by its Message-ID.
	check := func(messageID string) {
		t.Helper()
		sync1(t, e)
		if len(f.drafts) != 1 {
			t.Fatalf("drafts on the server: %v", f.drafts)
		}
		ids, _ := st.Remotes(box(t, st, store.RoleDrafts, "").ID)
		if len(ids) != 1 {
			t.Fatalf("drafts in the cache: %v", ids)
		}
		for id := range ids {
			ms, _ := st.ByRemote("g", id)
			for _, m := range ms {
				if m.MessageID != messageID {
					t.Errorf("Message-ID %q, want %q", m.MessageID, messageID)
				}
			}
		}
	}
	save("d1@x")
	check("d1@x")
	save("d1@x")
	check("d1@x")

	// After a restart.
	e = New(e.cfg)
	save("d1@x")
	check("d1@x")

	// Deleted in another client while it is written.
	for d, id := range f.drafts {
		f.remove(id)
		delete(f.drafts, d)
	}
	save("d1@x")
	check("d1@x")

	if err := e.DiscardDraft(ctx, "d1@x"); err != nil {
		t.Fatal(err)
	}
	sync1(t, e)
	if ids, _ := st.Remotes(box(t, st, store.RoleDrafts, "").ID); len(f.drafts) != 0 || len(ids) != 0 {
		t.Fatalf("after discarding: %v on the server, %v in the cache", f.drafts, ids)
	}

	// One another client saved goes by Gmail's Message-ID.
	id := f.add("t-o", "me@gmail.com", "other", 0, "DRAFT")
	f.drafts["other"] = id
	mid := strings.Trim(f.msgs[id].headers["Message-ID"], "<>")
	save(mid)
	check(mid)
	save(mid)
	check(mid)
}

// The cache reads a draft before Fumi hears that it was saved.
func TestDraftReadBeforeSaved(t *testing.T) {
	f := newFake(t)
	e, st := newEngine(t, f)
	id := f.add("t-d", "me@gmail.com", "d", 0, "DRAFT")
	sync1(t, e)
	if err := st.SetRemoteDraft("g", "d1@x", "r1", id); err != nil {
		t.Fatal(err)
	}
	ms, _ := st.ByRemote("g", id)
	if len(ms) != 2 {
		t.Fatalf("copies %+v", ms)
	}
	for _, m := range ms {
		if m.MessageID != "d1@x" {
			t.Errorf("Message-ID %q", m.MessageID)
		}
	}
}

// Where the history no longer reaches back, the messages the cache has
// stay, bodies, ops and all, and only those it lacks are read.
func TestHistoryGone(t *testing.T) {
	f := newFake(t)
	keep := f.add("t1", "Lin <lin@example.com>", "Keep", 5*time.Hour, "INBOX", "UNREAD")
	archived := f.add("t2", "Bo <bo@example.com>", "Archived", 4*time.Hour, "INBOX")
	trashed := f.add("t3", "Ada <ada@example.com>", "Trashed", 3*time.Hour, "INBOX", "Label_7")
	deleted := f.add("t4", "Zed <zed@example.com>", "Deleted", 2*time.Hour, "INBOX")
	starred := f.add("t5", "Cy <cy@example.com>", "Starred", time.Hour, "INBOX", "UNREAD")
	halfRead := f.add("t8", "Ivy <ivy@example.com>", "Half read", 30*time.Minute, "INBOX", "UNREAD")
	e, st := newEngine(t, f)
	sync1(t, e)
	inbox := box(t, st, store.RoleInbox, "")
	copyIn := func(id string) store.Message {
		t.Helper()
		ms, _ := st.ByRemote("g", id)
		for _, m := range ms {
			if m.Mailbox == inbox.ID {
				return m
			}
		}
		t.Fatalf("%s is not in the inbox: %+v", id, ms)
		return store.Message{}
	}
	before := copyIn(keep)
	if err := e.FetchBody(context.Background(), before); err != nil {
		t.Fatal(err)
	}
	// An op whose time has not come, against what the server says.
	if _, err := st.Enqueue("g", []store.Op{{Message: before.ID, Kind: store.OpFlag, Flag: store.Seen, Set: true, Due: time.Now().Add(time.Hour)}}); err != nil {
		t.Fatal(err)
	}

	// Read in All Mail alone here, and on the server.
	ms, _ := st.ByRemote("g", halfRead)
	for _, m := range ms {
		if m.Mailbox != inbox.ID {
			if _, err := st.Enqueue("g", []store.Op{{Message: m.ID, Kind: store.OpFlag, Flag: store.Seen, Set: true, Due: time.Now()}}); err != nil {
				t.Fatal(err)
			}
		}
	}

	f.setLabels(archived, nil, []string{"INBOX"})
	f.setLabels(trashed, []string{"TRASH"}, []string{"INBOX"})
	f.setLabels(starred, []string{"STARRED"}, []string{"UNREAD"})
	f.remove(deleted)
	fresh := f.add("t6", "Mio <mio@example.com>", "Fresh", 0, "INBOX", "UNREAD")
	f.forgot, f.read = f.hid, nil
	sync1(t, e)

	if !slices.Equal(f.read, []string{fresh}) {
		t.Errorf("read %v, want %s alone", f.read, fresh)
	}
	after := copyIn(keep)
	if after.ID != before.ID || after.Flags&store.Seen == 0 {
		t.Errorf("the message kept was %d, is %+v", before.ID, after)
	}
	if b, ok, _ := st.Body(after.ID); !ok || !strings.Contains(b.Text, "Keep") {
		t.Errorf("its body %+v %v", b, ok)
	}
	if ops, _ := st.DueOps("g", time.Now().Add(2*time.Hour)); len(ops) != 1 {
		t.Errorf("ops %+v", ops)
	}
	for name, c := range map[string]struct {
		b    store.Mailbox
		want []string
	}{
		"inbox": {inbox, []string{"Fresh", "Half read", "Keep", "Starred"}},
		"all":   {box(t, st, store.RoleAll, ""), []string{"Archived", "Fresh", "Half read", "Keep", "Starred"}},
		"trash": {box(t, st, store.RoleTrash, ""), []string{"Trashed"}},
		"stars": {box(t, st, store.RoleFlagged, ""), []string{"Starred"}},
		"label": {box(t, st, "", "Projects/Fumi"), []string{"Trashed"}},
	} {
		if got := subjects(st, c.b); !slices.Equal(got, c.want) {
			t.Errorf("%s %v, want %v", name, got, c.want)
		}
	}
	if m := copyIn(starred); m.Flags != store.Seen|store.Flagged {
		t.Errorf("flags %v", m.Flags)
	}

	if m := copyIn(halfRead); m.Flags&store.Seen == 0 {
		t.Error("read in All Mail, unread in the inbox")
	}

	// The history goes on from there.
	f.add("t7", "Lin <lin@example.com>", "Later", 0, "INBOX")
	sync1(t, e)
	if got := subjects(st, inbox); !slices.Contains(got, "Later") {
		t.Errorf("inbox after %v", got)
	}
}
