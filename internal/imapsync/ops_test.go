package imapsync

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
)

// run starts an engine on srv's account and waits for the first sync.
func run(t *testing.T, srv server) (*Engine, *store.Store, map[string]store.Mailbox) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	host, port, _ := net.SplitHostPort(srv.addr)
	acc := config.Account{ID: "a", Username: "me", IMAP: config.Server{Host: host, Port: atoi(port), Security: config.Plain}}
	ready := make(chan struct{}, 1)
	e := New(Config{Account: acc, Password: func() (string, error) { return "pw", nil }, Store: st, Status: func(s backend.Status) {
		if s.State == backend.Ready {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-ready:
	case <-time.After(time.Minute):
		t.Fatal("no first sync")
	}
	boxes, _ := st.Mailboxes("a")
	byName := map[string]store.Mailbox{}
	for _, b := range boxes {
		byName[b.Name] = b
	}
	return e, st, byName
}

// look signs in as another client and returns the UIDs and flags of a
// mailbox's messages.
func look(t *testing.T, srv server, mailbox string) map[uint32][]imap.Flag {
	t.Helper()
	c, err := imapclient.DialInsecure(srv.addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Login("me", "pw").Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Select(mailbox, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		t.Fatal(err)
	}
	bufs, err := c.Fetch(imap.SeqSet{imap.SeqRange{Start: 1, Stop: 0}}, &imap.FetchOptions{UID: true, Flags: true}).Collect()
	if err != nil {
		return nil
	}
	out := map[uint32][]imap.Flag{}
	for _, b := range bufs {
		out[uint32(b.UID)] = b.Flags
	}
	return out
}

func targets(t *testing.T, st *store.Store, b store.Mailbox) []store.Target {
	t.Helper()
	threads, _ := st.Threads(b.ID)
	out, _ := st.Targets("a", b.ID, threads)
	return out
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("never")
}

func TestEngineMakesOps(t *testing.T) {
	srv := serve(t)
	srv.user.Create("Archive", nil)
	srv.user.Create("Trash", nil)
	srv.add(t, "INBOX", first)
	srv.add(t, "INBOX", later)
	e, st, boxes := run(t, srv)
	inbox := targets(t, st, boxes["INBOX"])
	if len(inbox) != 2 {
		t.Fatalf("inbox %+v", inbox)
	}
	now := time.Now()
	st.Enqueue("a", []store.Op{
		{Message: inbox[0].ID, Kind: store.OpFlag, Flag: store.Seen, Set: true, Due: now},
		{Message: inbox[0].ID, Kind: store.OpMove, Dest: boxes["Archive"].ID, Due: now},
		{Message: inbox[1].ID, Kind: store.OpMove, Dest: boxes["Trash"].ID, Due: now},
	})
	e.Kick()
	eventually(t, func() bool { return len(look(t, srv, "INBOX")) == 0 && len(look(t, srv, "Archive")) == 1 })
	for _, f := range look(t, srv, "Archive") {
		if !slices.Contains(f, imap.FlagSeen) {
			t.Errorf("archived without being read: %v", f)
		}
	}
	// The cache learns of the copies where they went.
	until(t, st, func() bool {
		return len(targets(t, st, boxes["Archive"])) == 1 && len(targets(t, st, boxes["Trash"])) == 1
	})

	trash := targets(t, st, boxes["Trash"])
	st.Enqueue("a", []store.Op{{Message: trash[0].ID, Kind: store.OpExpunge, Due: now}})
	e.Kick()
	eventually(t, func() bool { return len(look(t, srv, "Trash")) == 0 })
	until(t, st, func() bool { _, left := st.NextOp("a"); return !left })
}

func TestEngineAppends(t *testing.T) {
	srv := serve(t)
	srv.user.Create("Drafts", nil)
	e, st, boxes := run(t, srv)
	ctx := context.Background()
	if _, err := e.append(ctx, store.RoleSent, []byte(later), imap.FlagSeen); err != nil {
		t.Fatal(err)
	}
	until(t, st, func() bool { return len(targets(t, st, boxes["Sent"])) == 1 })
	draft := func(body string) []byte {
		return []byte(crlf("From: me@example.com\nSubject: Draft\nMessage-ID: <d@example.com>\n\n" + body + "\n"))
	}
	first, err := e.append(ctx, store.RoleDrafts, draft("one"), imap.FlagDraft)
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.append(ctx, store.RoleDrafts, draft("two"), imap.FlagDraft)
	if err != nil || first == 0 || second == first {
		t.Fatalf("uids %d %d %v", first, second, err)
	}
	if err := e.discardDrafts(ctx, "<d@example.com>", second); err != nil {
		t.Fatal(err)
	}
	left := look(t, srv, "Drafts")
	if _, ok := left[second]; len(left) != 1 || !ok {
		t.Errorf("drafts %v", left)
	}
	if err := e.discardDrafts(ctx, "<d@example.com>", 0); err != nil {
		t.Fatal(err)
	}
	if left := look(t, srv, "Drafts"); len(left) != 0 {
		t.Errorf("drafts %v", left)
	}
	// What the engine fetches for the user still reads after a draft's
	// mailbox was selected to write.
	until(t, st, func() bool { return len(targets(t, st, boxes["Sent"])) == 1 })
	sent := targets(t, st, boxes["Sent"])
	m, _, _ := st.Message(sent[0].ID)
	if err := e.FetchBody(ctx, m); err != nil {
		t.Fatal(err)
	}
}

// A server without MOVE and UIDPLUS gets a copy, and the original marked
// deleted, which the cache hides; no EXPUNGE takes what others marked.
func TestEngineMovesWithoutMove(t *testing.T) {
	srv := serveCaps(t, imap.CapSet{imap.CapIMAP4rev1: {}})
	srv.user.Create("Archive", nil)
	srv.add(t, "INBOX", first)
	srv.add(t, "INBOX", later)
	e, st, boxes := run(t, srv)
	inbox := targets(t, st, boxes["INBOX"])
	st.Enqueue("a", []store.Op{{Message: inbox[0].ID, Kind: store.OpMove, Dest: boxes["Archive"].ID, Due: time.Now()}})
	e.Kick()
	eventually(t, func() bool { return len(look(t, srv, "Archive")) == 1 })
	left := look(t, srv, "INBOX")
	if len(left) != 2 || !slices.Contains(left[1], imap.FlagDeleted) {
		t.Errorf("inbox %v", left)
	}
	e.Wake()
	until(t, st, func() bool { return len(targets(t, st, boxes["Archive"])) == 1 })
	if got := targets(t, st, boxes["INBOX"]); len(got) != 1 {
		t.Errorf("inbox shows %+v", got)
	}
}

func TestEngineRefusesOpsOnAMailboxMadeAgain(t *testing.T) {
	srv := serve(t)
	srv.user.Create("Trash", nil)
	srv.add(t, "Trash", first)
	e, st, boxes := run(t, srv)
	trash := targets(t, st, boxes["Trash"])
	if len(trash) != 1 {
		t.Fatalf("trash %+v", trash)
	}
	st.Enqueue("a", []store.Op{{Message: trash[0].ID, Kind: store.OpExpunge, Due: time.Now().Add(time.Second)}})
	// Made again while the op waits: UID 1 is another message now.
	srv.user.Delete("Trash")
	srv.user.Create("Trash", nil)
	srv.add(t, "Trash", later)
	e.Kick()
	until(t, st, func() bool { _, left := st.NextOp("a"); return !left })
	if got := look(t, srv, "Trash"); len(got) != 1 {
		t.Errorf("the new message was deleted: %v", got)
	}
}

func TestFetchBodyOfExpungedMessage(t *testing.T) {
	srv := serve(t)
	srv.add(t, "Sent", later)
	e, st, boxes := run(t, srv)
	sent := targets(t, st, boxes["Sent"])
	if len(sent) != 1 {
		t.Fatalf("sent %+v", sent)
	}
	m, _, _ := st.Message(sent[0].ID)
	c, err := imapclient.DialInsecure(srv.addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Login("me", "pw").Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Select("Sent", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	// Another client removes it between the sync and the fetch.
	if err := c.Store(imap.UIDSetNum(imap.UID(m.UID)), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Expunge().Close(); err != nil {
		t.Fatal(err)
	}
	if err := e.fetchBody(c, m); err != nil {
		t.Fatal(err)
	}
	if uids, _ := st.UIDs(boxes["Sent"].ID); len(uids) != 0 {
		t.Errorf("the message gone stays, for prefetch to ask for again: %v", uids)
	}
}
