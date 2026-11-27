package imapsync

import (
	"bufio"
	"context"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
)

// TestQResyncSync syncs a mailbox against a server that has QRESYNC, which
// imapmemserver lacks: the UID FETCH of the changed flags also tells which
// cached messages went, so the sync never lists the mailbox's UIDs.
func TestQResyncSync(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	boxes, err := st.SetMailboxes("a", []store.Mailbox{{Name: "INBOX", Role: store.RoleInbox}})
	if err != nil {
		t.Fatal(err)
	}
	inbox := boxes[0]
	var msgs []store.Message
	for uid := uint32(1); uid <= 5; uid++ {
		msgs = append(msgs, store.Message{Account: "a", Mailbox: inbox.ID, UID: uid, Subject: "m", Date: time.Now()})
	}
	if err := st.AddMessages(msgs); err != nil {
		t.Fatal(err)
	}
	if err := st.SetMailboxState(inbox.ID, 7, 6, 100); err != nil {
		t.Fatal(err)
	}
	inbox.UIDValidity, inbox.UIDNext, inbox.ModSeq = 7, 6, 100

	clientConn, serverConn := net.Pipe()
	var mu sync.Mutex
	var commands []string
	go func() {
		br := bufio.NewReader(serverConn)
		say := func(lines ...string) {
			for _, l := range lines {
				io.WriteString(serverConn, l+"\r\n")
			}
		}
		say("* OK [CAPABILITY IMAP4rev1 CONDSTORE QRESYNC] ready")
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			tag, cmd, _ := strings.Cut(strings.TrimSpace(line), " ")
			mu.Lock()
			commands = append(commands, cmd)
			mu.Unlock()
			switch {
			case strings.HasPrefix(cmd, "ENABLE"):
				say("* ENABLED QRESYNC")
			case strings.HasPrefix(cmd, "EXAMINE"), strings.HasPrefix(cmd, "SELECT"):
				say("* 3 EXISTS", "* OK [UIDVALIDITY 7] ok", "* OK [UIDNEXT 6] ok", "* OK [HIGHESTMODSEQ 130] ok")
			case strings.HasPrefix(cmd, "UID FETCH"):
				say("* 1 FETCH (UID 1 FLAGS (\\Seen) MODSEQ (120))", "* VANISHED (EARLIER) 2:3")
			}
			say(tag + " OK done")
		}
	}()
	c := imapclient.New(clientConn, nil)
	defer c.Close()
	if _, err := c.Enable(imap.CapQResync).Wait(); err != nil {
		t.Fatal(err)
	}

	e := New(Config{Account: config.Account{ID: "a"}, Store: st, Metered: func() bool { return true }})
	if err := e.syncMailbox(context.Background(), c, inbox); err != nil {
		t.Fatal(err)
	}

	if uids, _ := st.UIDs(inbox.ID); !slices.Equal(uids, []uint32{1, 4, 5}) {
		t.Errorf("cached UIDs %v, want 1, 4, 5", uids)
	}
	ids, _ := st.IDsOf(inbox.ID, []uint32{1})
	if len(ids) != 1 {
		t.Fatal("message 1 is gone")
	}
	if m, _, _ := st.Message(ids[0]); m.Flags&store.Seen == 0 {
		t.Errorf("message 1 flags %v, want seen", m.Flags)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.ContainsFunc(commands, func(c string) bool { return strings.Contains(c, "(CHANGEDSINCE 100 VANISHED)") }) {
		t.Errorf("no FETCH with VANISHED in %q", commands)
	}
	if slices.ContainsFunc(commands, func(c string) bool { return strings.Contains(c, "SEARCH") }) {
		t.Errorf("the sync listed UIDs: %q", commands)
	}
}
