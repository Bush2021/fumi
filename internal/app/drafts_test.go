package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/richtext"

	"github.com/Bush2021/fumi/internal/store"
)

// serverDraft puts in Drafts a draft another client saved, as Gmail lists
// it: without its parts, which its body tells.
func serverDraft(t *testing.T, h *harness, f *fakeEngine, id, raw string) store.Message {
	t.Helper()
	drafts := h.box("Drafts")
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: drafts.ID, Remote: "r-" + id, MessageID: id, Subject: "Quote",
		From: store.Address{Addr: "me@example.org"}, Date: time.Now(), Flags: store.Seen | store.Draft}})
	got, _ := h.store.WithoutBodies(drafts.ID, time.Time{}, 10)
	i := slices.IndexFunc(got, func(m store.Message) bool { return m.MessageID == id })
	if i < 0 {
		t.Fatal("no draft")
	}
	f.raw[got[i].ID] = []byte(strings.ReplaceAll(raw, "\n", "\r\n"))
	return got[i]
}

func openDraft(t *testing.T, h *harness, f *fakeEngine, m store.Message) *composer {
	t.Helper()
	cm, err := h.draftToEdit(f, m)
	if err != nil {
		t.Fatal(err)
	}
	cm.seen = cm.state()
	return cm
}

// A draft another client saved opens with its files, and closing it
// unchanged leaves the server's copy alone.
func TestDraftFromServer(t *testing.T) {
	h := newHarness(t, false)
	f := h.fake()
	f.st = h.store
	m := serverDraft(t, h, f, "d2", `From: me@example.org
To: lin@example.com
Subject: Quote
Message-ID: <d2>
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary=b

--b
Content-Type: text/plain; charset=utf-8

另一台电脑写的
--b
Content-Type: application/pdf
Content-Disposition: attachment; filename=quote.pdf

%PDF
--b--
`)
	f.parts["quote.pdf"] = []byte("%PDF")
	cm := openDraft(t, h, f, m)
	if !strings.Contains(cm.doc.Text().PlainText(), "另一台电脑写的") || len(cm.files.Peek()) != 1 || cm.files.Peek()[0].name != "quote.pdf" {
		t.Fatalf("opened %q with %d files", cm.doc.Text().PlainText(), len(cm.files.Peek()))
	}
	h.keepDraft(cm)
	h.settle()
	if slices.Contains(f.boxes, "save draft d2") {
		t.Error("a draft closed unchanged went to the server")
	}
	cm.subject.Set("Quote, again")
	h.keepDraft(cm)
	h.settle()
	if !slices.Contains(f.boxes, "save draft d2") {
		t.Errorf("a changed draft stayed off the server: %q", f.boxes)
	}
}

// A draft kept on disk opens from the server once another client saved it
// there after Fumi did.
func TestDraftChangedElsewhere(t *testing.T) {
	for _, c := range []struct {
		name     string
		uploaded time.Duration // before now
		pending  bool
		want     string
	}{
		{"newer on the server", time.Hour, false, "新的文字"},
		{"Fumi's copy", 0, false, "旧的文字"},
		{"changes not uploaded", time.Hour, true, "旧的文字"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, false)
			f := h.fake()
			f.st = h.store
			m := serverDraft(t, h, f, "d3", "From: me@example.org\nSubject: Quote\nMessage-ID: <d3>\nContent-Type: text/plain; charset=utf-8\n\n新的文字\n")
			dir := h.draftDir("d3")
			b, err := json.Marshal(draft{Account: "a", MessageID: "d3", Subject: "Quote", Body: richtext.NewText("旧的文字"),
				Pending: c.pending, Uploaded: time.Now().Add(-c.uploaded)})
			if err == nil {
				err = os.MkdirAll(dir, 0o700)
			}
			if err == nil {
				err = os.WriteFile(filepath.Join(dir, "draft.json"), b, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := openDraft(t, h, f, m).doc.Text().PlainText(); !strings.Contains(got, c.want) {
				t.Errorf("opened %q, want %q", got, c.want)
			}
		})
	}
}
