package imapsync

import (
	"bytes"
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
)

type literal struct{ *bytes.Reader }

func (l literal) Size() int64 { return int64(l.Len()) }

func crlf(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
}

var first = crlf(`From: Ada <ada@example.com>
To: me@example.com
Subject: =?GBK?B?1tyxqA==?=
Message-ID: <a@example.com>
Date: Mon, 02 Nov 2026 09:00:00 +0000
Content-Type: text/plain; charset=GBK
Content-Transfer-Encoding: base64

1tyxqA==
`)

var reply = crlf(`From: Bo <bo@example.com>
To: me@example.com
Subject: Re: report
Message-ID: <b@example.com>
In-Reply-To: <a@example.com>
References: <a@example.com>
Date: Mon, 02 Nov 2026 10:00:00 +0000
Content-Type: multipart/related; boundary=X

--X
Content-Type: text/html; charset=utf-8

<p>See <img src="cid:logo@x"></p>
--X
Content-Type: image/png
Content-ID: <logo@x>
Content-Transfer-Encoding: base64

iVBORw0KGgo=
--X--
`)

var later = crlf(`From: Cy <cy@example.com>
To: me@example.com
Subject: News
Message-ID: <c@example.com>
List-Unsubscribe: <mailto:leave@example.com?subject=stop>,
 <https://example.com/u/1>
List-Unsubscribe-Post: List-Unsubscribe=One-Click
Date: Tue, 03 Nov 2026 10:00:00 +0000
Content-Type: text/plain

Fresh news
`)

type server struct {
	addr string
	user *imapmemserver.User
}

func serve(t *testing.T) server {
	t.Helper()
	return serveCaps(t, imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIMAP4rev2: {}})
}

func serveCaps(t *testing.T, caps imap.CapSet) server {
	t.Helper()
	mem := imapmemserver.New()
	user := imapmemserver.NewUser("me", "pw")
	mem.AddUser(user)
	if err := user.Create("INBOX", nil); err != nil && !strings.Contains(err.Error(), "exist") {
		t.Fatal(err)
	}
	user.Create("Sent", nil)
	s := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         caps,
		InsecureAuth: true,
		Logger:       nopLogger{},
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve(ln)
	t.Cleanup(func() { s.Close() })
	return server{addr: ln.Addr().String(), user: user}
}

type nopLogger struct{}

func (nopLogger) Printf(string, ...any) {}

func (s server) add(t *testing.T, mailbox, msg string) {
	t.Helper()
	if _, err := s.user.Append(mailbox, literal{bytes.NewReader([]byte(msg))}, &imap.AppendOptions{}); err != nil {
		t.Fatal(err)
	}
}

// until waits for the cache to satisfy ok, which the engine's writes make
// it check again.
func until(t *testing.T, st *store.Store, ok func() bool) {
	t.Helper()
	changed := make(chan struct{}, 1)
	off := st.OnChange(func(store.Change) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	defer off()
	// Guards a hang, never tuned: the engine writes as it goes.
	guard := time.After(time.Minute)
	for !ok() {
		select {
		case <-changed:
		case <-time.After(100 * time.Millisecond):
		case <-guard:
			t.Fatal("the cache never got there")
		}
	}
}

func TestEngineSyncs(t *testing.T) {
	srv := serve(t)
	srv.add(t, "INBOX", first)
	srv.add(t, "INBOX", reply)
	st, err := store.Open(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	host, port, _ := net.SplitHostPort(srv.addr)
	acc := config.Account{ID: "a", Username: "me", IMAP: config.Server{Host: host, Port: atoi(port), Security: config.Plain}}
	e := New(Config{Account: acc, Password: func() (string, error) { return "pw", nil }, Store: st})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	var inbox store.Mailbox
	until(t, st, func() bool {
		boxes, _ := st.Mailboxes("a")
		for _, b := range boxes {
			if b.Role == store.RoleInbox {
				inbox = b
				uids, _ := st.UIDs(b.ID)
				return len(uids) == 2
			}
		}
		return false
	})
	threads, _ := st.Threads(inbox.ID)
	if len(threads) != 1 {
		t.Fatalf("threads %v", threads)
	}
	msgs, _ := st.ThreadMessages(threads[0], inbox.ID)
	if len(msgs) != 2 || msgs[0].Subject != "周报" || msgs[1].From.Name != "Bo" {
		t.Fatalf("messages %+v", msgs)
	}
	// The bodies of recent messages come without asking; these are older.
	if err := e.FetchBody(context.Background(), msgs[0]); err != nil {
		t.Fatal(err)
	}
	if err := e.FetchBody(context.Background(), msgs[1]); err != nil {
		t.Fatal(err)
	}
	if b, ok, _ := st.Body(msgs[0].ID); !ok || strings.TrimSpace(b.Text) != "周报" {
		t.Errorf("plain body %q", b.Text)
	}
	if b, ok, _ := st.Body(msgs[1].ID); !ok || !strings.Contains(b.HTML, "cid:logo@x") {
		t.Errorf("html body %q", b.HTML)
	}
	if typ, data, ok := st.InlinePart(msgs[1].ID, "logo@x"); !ok || typ != "image/png" || !bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G'}) {
		t.Errorf("inline %v %q %q", ok, typ, data)
	}
	if raw, err := e.FetchRaw(context.Background(), msgs[1]); err != nil || string(raw) != reply {
		t.Errorf("raw %q, %v", raw, err)
	}
	if rel := msgs[1].Structure.Related; len(rel) != 1 {
		t.Errorf("related %+v", rel)
	} else if data, err := e.FetchPart(context.Background(), msgs[1], rel[0]); err != nil || !bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G'}) {
		t.Errorf("part %q, %v", data, err)
	}

	// News comes to the inbox while the engine waits.
	srv.add(t, "INBOX", later)
	e.Wake()
	until(t, st, func() bool { uids, _ := st.UIDs(inbox.ID); return len(uids) == 3 })
	if hits, _ := st.Search("a", store.ParseQuery("subject:News"), 1); len(hits) == 1 {
		news, _ := st.ThreadMessages(hits[0].Thread, inbox.ID)
		if len(news) != 1 || news[0].ListUnsubscribe != "<mailto:leave@example.com?subject=stop>, <https://example.com/u/1>" || !news[0].OneClick {
			t.Errorf("unsubscribe %+v", news)
		}
	} else {
		t.Errorf("hits %v", hits)
	}

	// Another client reads and expunges.
	c, err := imapclient.DialInsecure(srv.addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Login("me", "pw").Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	c.Store(imap.UIDSetNum(1), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close()
	c.Store(imap.UIDSetNum(3), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagSeen}}, nil).Close()
	if err := c.Expunge().Close(); err != nil {
		t.Fatal(err)
	}
	e.Wake()
	until(t, st, func() bool {
		uids, _ := st.UIDs(inbox.ID)
		boxes, _ := st.Mailboxes("a")
		unread := -1
		for _, b := range boxes {
			if b.ID == inbox.ID {
				unread = b.Unread
			}
		}
		return len(uids) == 2 && uids[0] == 2 && unread == 1
	})
}

func TestEngineRefusedPassword(t *testing.T) {
	srv := serve(t)
	host, port, _ := net.SplitHostPort(srv.addr)
	err := Test(context.Background(), config.Server{Host: host, Port: atoi(port), Security: config.Plain}, "me", "wrong")
	if err == nil || !strings.Contains(err.Error(), backend.ErrAuth.Error()) {
		t.Errorf("err %v", err)
	}
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}

func TestEngineFolders(t *testing.T) {
	srv := serve(t)
	srv.user.Create("Projects", nil)
	srv.user.Create("Projects/Fumi", nil)
	srv.add(t, "Projects/Fumi", later)
	st, err := store.Open(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	host, port, _ := net.SplitHostPort(srv.addr)
	acc := config.Account{ID: "a", Username: "me", IMAP: config.Server{Host: host, Port: atoi(port), Security: config.Plain}}
	e := New(Config{Account: acc, Password: func() (string, error) { return "pw", nil }, Store: st})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	named := func(name string) (store.Mailbox, bool) {
		boxes, _ := st.Mailboxes("a")
		for _, b := range boxes {
			if b.Name == name {
				return b, true
			}
		}
		return store.Mailbox{}, false
	}
	has := func(name string) bool { _, ok := named(name); return ok }
	until(t, st, func() bool { b, ok := named("Projects/Fumi"); u, _ := st.UIDs(b.ID); return ok && len(u) == 1 })
	proj, ok := named("Projects")
	if !ok {
		t.Fatal("no Projects")
	}
	if err := e.CreateMailbox(context.Background(), proj.ID, "Old"); err != nil {
		t.Fatal(err)
	}
	until(t, st, func() bool { return has("Projects/Old") })
	fumi, _ := named("Projects/Fumi")
	if err := e.RenameMailbox(context.Background(), fumi.ID, "Design"); err != nil {
		t.Fatal(err)
	}
	// The cache renames at once, keeping the messages.
	b, ok := named("Projects/Design")
	if u, _ := st.UIDs(b.ID); !ok || len(u) != 1 {
		t.Fatalf("renamed %v %v", ok, u)
	}
	if err := e.DeleteMailbox(context.Background(), proj.ID); err != nil {
		t.Fatal(err)
	}
	until(t, st, func() bool { return !has("Projects") && !has("Projects/Design") && !has("Projects/Old") })
}

func TestEngineSearch(t *testing.T) {
	srv := serve(t)
	srv.add(t, "INBOX", first)
	srv.add(t, "Sent", later)
	st, err := store.Open(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	host, port, _ := net.SplitHostPort(srv.addr)
	acc := config.Account{ID: "a", Username: "me", IMAP: config.Server{Host: host, Port: atoi(port), Security: config.Plain}}
	e := New(Config{Account: acc, Password: func() (string, error) { return "pw", nil }, Store: st, Metered: func() bool { return true }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	until(t, st, func() bool { h, _ := st.Search("a", store.ParseQuery("subject:News"), 1); return len(h) == 1 })
	// The body's words, which the cache has not fetched.
	ids, err := e.Search(context.Background(), "Fresh")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 {
		t.Fatalf("ids %v", ids)
	}
	if m, _, _ := st.Message(ids[0]); m.Subject != "News" || m.HasBody {
		t.Errorf("found %+v", m)
	}
	if ids, _ := e.Search(context.Background(), "is:unread"); ids != nil {
		t.Errorf("flags alone asked the server: %v", ids)
	}
}


// TestEngineSnippets gives old mail, whose bodies wait to be opened, the
// start of its text for the list.
func TestEngineSnippets(t *testing.T) {
	srv := serve(t)
	srv.add(t, "INBOX", "From: Ada <ada@example.com>\r\nTo: me@example.com\r\nSubject: Old\r\nMessage-ID: <old@x>\r\n"+
		"Date: Mon, 6 Jan 2020 10:00:00 +0000\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nThe old news is good news.\r\n")
	st, err := store.Open(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	host, port, _ := net.SplitHostPort(srv.addr)
	acc := config.Account{ID: "a", Username: "me", IMAP: config.Server{Host: host, Port: atoi(port), Security: config.Plain}}
	e := New(Config{Account: acc, Password: func() (string, error) { return "pw", nil }, Store: st})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	var m store.Message
	until(t, st, func() bool {
		hits, _ := st.Search("a", store.ParseQuery("subject:Old"), 1)
		if len(hits) == 0 {
			return false
		}
		msgs, _ := st.ThreadMessages(hits[0].Thread, 0)
		m = msgs[0]
		return m.Snippet != ""
	})
	if m.Snippet != "The old news is good news." || m.HasBody {
		t.Errorf("snippet %q, body %v", m.Snippet, m.HasBody)
	}
}
