package app

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/emersion/go-message/mail"

	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
)

func TestReply(t *testing.T) {
	h := newHarness(t, false)
	h.accounts.List[0].Name = "Kaede"
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyR)
	h.settle()
	if !h.tt.HasText("林晓 <lin@example.com>") || !h.tt.HasText("显示原文") {
		t.Fatalf("no reply: %q", h.tt.Texts())
	}
	h.shot(t, "reply")
	h.tt.Type("收到，明天给你。")
	h.settle()
	h.tt.Key(ui.Ctrl, ui.KeyEnter)
	h.settle()
	if h.inline != nil {
		t.Fatal("the composer is still open")
	}
	items, _ := h.outbox.List()
	if len(items) != 1 || items[0].Rcpt[0] != "lin@example.com" || items[0].Answers == 0 {
		t.Fatalf("outbox %+v", items)
	}
	raw, _ := h.outbox.Raw(items[0].ID)
	r, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := r.Header.Subject(); s != "Re: 本周周报" {
		t.Errorf("subject %q", s)
	}
	// The made-up mail's IDs have no @, which a reader of headers refuses.
	if !bytes.Contains(raw, []byte("In-Reply-To: <w3>")) || !bytes.Contains(raw, []byte("References: <w1> <w2> <w3>")) {
		t.Errorf("no In-Reply-To or References:\n%s", raw)
	}
	var text string
	for {
		p, err := r.NextPart()
		if err != nil {
			break
		}
		if h, ok := p.Header.(*mail.InlineHeader); ok {
			if ct, _, _ := h.ContentType(); ct == "text/plain" {
				b, _ := io.ReadAll(p.Body)
				text = strings.ReplaceAll(string(b), "\r\n", "\n")
			}
		}
	}
	if !strings.HasPrefix(text, "收到，明天给你。\n") || !strings.Contains(text, "写道：\n> 好的，那我先把搜索的中文分词做完。") {
		t.Errorf("text %q", text)
	}
	if !h.tt.HasText("发件箱") {
		t.Errorf("no outbox in the sidebar: %q", h.tt.Texts())
	}
}

func TestDraftKeptAndDropped(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyR)
	h.settle()
	h.tt.Type("还没写完")
	h.settle()
	h.tt.Advance(2 * time.Second)
	h.settle()
	cm := h.inline
	if cm.messageID == "" {
		t.Fatal("no Message-ID")
	}
	dir := h.draftDir(cm.messageID)
	b, err := os.ReadFile(filepath.Join(dir, "draft.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte("还没写完")) || !bytes.Contains(b, []byte("\"Pending\":true")) {
		t.Errorf("draft %s", b)
	}
	back, err := h.loadDraft(store.Message{Account: "a", MessageID: cm.messageID})
	if err != nil {
		t.Fatal(err)
	}
	if back.doc.Text().PlainText() != cm.doc.Text().PlainText() || back.subject != "Re: 本周周报" || back.inReplyTo != "w3" || back.quote.Intro == "" {
		t.Errorf("loaded %+v", back)
	}
	h.discard(cm)
	h.settle()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the draft stays: %v", err)
	}
}

func TestSuggestAddresses(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("GitHub")
	h.settle()
	h.tt.Key(0, ui.KeyF)
	h.settle()
	h.tt.Type("lin")
	h.settle()
	h.tt.Advance(time.Second)
	h.settle()
	if !h.tt.HasText("林晓 <lin@example.com>") {
		t.Fatalf("no suggestion: %q", h.tt.Texts())
	}
	h.shot(t, "forward")
	h.tt.Key(0, ui.KeyDown)
	h.tt.Key(0, ui.KeyEnter)
	h.settle()
	if len(h.inline.to) != 1 || h.inline.to[0] != "林晓 <lin@example.com>" {
		t.Errorf("to %q", h.inline.to)
	}
	if h.inline.subject != "Fwd: [Bush2021/fumi] Add the reader (#12)" {
		t.Errorf("subject %q", h.inline.subject)
	}
}

func TestDraftKeepsReplacedFile(t *testing.T) {
	h := newHarness(t, false)
	cm := newComposer("a")
	cm.messageID = "x@kaede.dev"
	cm.quote.Inline = []mailout.Inline{{ContentID: "logo@x", Name: "logo.png", Type: "image/png", Data: []byte("png")}}
	save := func() {
		done := make(chan struct{})
		h.saveLocal(cm, true, done)
		<-done
	}
	cm.files = []attachment{{"report.pdf", "application/pdf", []byte("first")}}
	save()
	cm.files = []attachment{{"report.pdf", "application/pdf", []byte("second")}}
	save()
	back, err := h.loadDraft(store.Message{Account: "a", MessageID: cm.messageID})
	if err != nil {
		t.Fatal(err)
	}
	if len(back.files) != 1 || back.files[0].name != "report.pdf" || string(back.files[0].data) != "second" {
		t.Errorf("files %+v", back.files)
	}
	if len(back.quote.Inline) != 1 || string(back.quote.Inline[0].Data) != "png" {
		t.Errorf("the quote's pictures %+v", back.quote.Inline)
	}
}

func TestSendKeepsComposerUntilQueued(t *testing.T) {
	h := newHarness(t, false)
	outbox := filepath.Join(filepath.Dir(h.draftsDir), "outbox")
	os.RemoveAll(outbox)
	os.WriteFile(outbox, nil, 0o600)
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyR)
	h.settle()
	h.tt.Type("收到")
	h.settle()
	h.tt.Key(ui.Ctrl, ui.KeyEnter)
	h.settle()
	cm := h.inline
	if cm == nil || cm.sent || cm.dropped || !strings.Contains(cm.err, "发件箱") {
		t.Fatalf("composer after a failed send %+v", cm)
	}
	if _, err := os.Stat(filepath.Join(h.draftDir(cm.messageID), "draft.json")); err != nil {
		t.Errorf("the draft is gone: %v", err)
	}
}
