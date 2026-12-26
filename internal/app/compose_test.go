package app

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"
	"github.com/emersion/go-message/mail"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

func TestReply(t *testing.T) {
	h := newHarness(t, false)
	h.accounts.List[0].Name = "Aki"
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyR)
	h.settle()
	if !slices.Contains(h.inline.Peek().to.Peek(), "林晓 <lin@example.com>") || !h.tt.HasText("发给") || !h.tt.HasText("显示原文") {
		t.Fatalf("no reply: %q", h.tt.Texts())
	}
	h.shot(t, "reply")
	h.tt.Type("收到，明天给你。")
	h.settle()
	h.tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
	if h.inline.Peek() != nil {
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
	// The reply shows below the thread at once; the outbox waits for the
	// time to take it back to pass.
	if !h.tt.HasText("正在发送") || h.tt.HasText("发件箱") {
		t.Errorf("%q", h.tt.Texts())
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
	cm := h.inline.Peek()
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
	if back.doc.Text().PlainText() != cm.doc.Text().PlainText() || back.subject.Peek() != "Re: 本周周报" || back.inReplyTo != "w3" || back.quote.Intro == "" {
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
	cm := h.inline.Peek()
	if to := cm.to.Peek(); len(to) != 1 || to[0] != "林晓 <lin@example.com>" {
		t.Errorf("to %q", to)
	}
	if s := cm.subject.Peek(); s != "Fwd: [Bush2021/fumi] Add the reader (#12)" {
		t.Errorf("subject %q", s)
	}
}

func TestDraftKeepsReplacedFile(t *testing.T) {
	h := newHarness(t, false)
	cm := newComposer("a", richtext.NewText(""))
	cm.messageID = "x@example.org"
	cm.quote.Inline = []mailout.Inline{{ContentID: "logo@x", Name: "logo.png", Type: "image/png", Data: []byte("png")}}
	save := func() {
		done := make(chan struct{})
		h.saveLocal(cm, true, done)
		<-done
	}
	cm.files.Set([]attachment{{"report.pdf", "application/pdf", []byte("first")}})
	save()
	// A name some system refuses goes out as it was attached all the same.
	cm.files.Set([]attachment{{"report.pdf", "application/pdf", []byte("second")}, {"aux.txt", "text/plain", []byte("third")}})
	save()
	back, err := h.loadDraft(store.Message{Account: "a", MessageID: cm.messageID})
	if err != nil {
		t.Fatal(err)
	}
	if files := back.files.Peek(); len(files) != 2 || files[0].name != "report.pdf" || string(files[0].data) != "second" || files[1].name != "aux.txt" {
		t.Errorf("files %+v", files)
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
	h.tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
	cm := h.inline.Peek()
	if cm == nil || cm.sent || cm.dropped || !strings.Contains(cm.err.Peek(), "发件箱") {
		t.Fatalf("composer after a failed send %+v", cm)
	}
	if _, err := os.Stat(filepath.Join(h.draftDir(cm.messageID), "draft.json")); err != nil {
		t.Errorf("the draft is gone: %v", err)
	}
}

// TestSendFails tells of a message that did not go, as the toast said it
// was sent, and once only.
func TestSendFails(t *testing.T) {
	h := newHarness(t, false)
	f := h.fake()
	f.refuse = errors.New("connection reset")
	var shown []mygo.NotificationOptions
	h.showNotification = func(o mygo.NotificationOptions) { shown = append(shown, o) }
	it, err := h.outbox.Add(mailout.Item{Account: "a", From: "me@example.org", Rcpt: []string{"lin@example.com"}, Subject: "周报"}, []byte("raw"), []byte("raw"), 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		done := make(chan error, 1)
		go func() { done <- h.sendItem(t.Context(), it) }()
		for len(done) == 0 {
			h.settle()
		}
		if <-done == nil {
			t.Fatal("sent")
		}
		h.settle()
		items, _ := h.outbox.List()
		it = items[0]
	}
	if !h.tt.HasText("邮件发送失败") || !h.tt.HasText("connection reset 稍后将自动重试。") {
		t.Errorf("%q", h.tt.Texts())
	}
	h.shot(t, "send-failed")
	if len(shown) != 1 || shown[0].Body != "周报" {
		t.Errorf("notifications %+v", shown)
	}
	h.OpenNotification(shown[0].ID)
	if h.nav.Peek() != navOutbox {
		t.Errorf("nav %q", h.nav.Peek())
	}
}

func TestUndoSend(t *testing.T) {
	h := newHarness(t, false)
	f := h.fake()
	f.hold = make(chan struct{})
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyR)
	h.settle()
	h.tt.Type("收到")
	h.settle()
	id := h.inline.Peek().messageID
	h.tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
	items, _ := h.outbox.List()
	if len(items) != 1 || items[0].MessageID != id || time.Until(items[0].Due) < h.undoSend()/2 {
		t.Fatalf("outbox %+v", items)
	}
	if _, err := os.Stat(filepath.Join(h.draftDir(id), "draft.json")); err != nil {
		t.Fatalf("no draft to take back: %v", err)
	}
	if !h.tt.HasText("邮件已发送") {
		t.Errorf("no 邮件已发送: %q", h.tt.Texts())
	}
	h.shot(t, "sent")
	if err := h.tt.Click("撤销"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.settle()
	// The servers delete the draft's copy only now, after the undo.
	close(f.hold)
	h.settle()
	if items, _ := h.outbox.List(); len(items) != 0 {
		t.Errorf("still in the outbox: %+v", items)
	}
	if cm := h.inline.Peek(); cm == nil || !strings.HasPrefix(cm.doc.Text().PlainText(), "收到") || cm.inReplyTo != "w3" || cm.sent {
		t.Fatalf("not opened again below the thread: %+v", cm)
	}
	// The draft goes back to the server after its copy there was deleted.
	if want := []string{"discard draft " + id, "save draft " + id}; !slices.Equal(f.boxes, want) {
		t.Errorf("drafts on the server %q, want %q", f.boxes, want)
	}
}

// After a restart a message leaves the outbox only once its draft opens.
func TestUndoSendWithoutDraft(t *testing.T) {
	h := newHarness(t, false)
	it, err := h.outbox.Add(mailout.Item{Account: "a", From: "me@example.org", Rcpt: []string{"lin@example.com"}, Subject: "周报",
		MessageID: "<gone@example.org>", Due: time.Now().Add(time.Hour)}, []byte("raw"), []byte("raw"), 0)
	if err != nil {
		t.Fatal(err)
	}
	h.unsend(it.ID)
	h.settle()
	if items, _ := h.outbox.List(); len(items) != 1 {
		t.Errorf("outbox %+v", items)
	}
	if h.inline.Peek() != nil {
		t.Error("a composer opened")
	}
}

// The time to take a message back starts once it is in the outbox.
func TestUndoSendCountsFromOutbox(t *testing.T) {
	h := newHarness(t, false)
	cm := newComposer("a", richtext.NewText("收到"))
	cm.to.Set([]string{"lin@example.com"})
	cm.subject.Set("周报")
	h.inline.Set(cm)
	h.settle()
	h.send(cm, time.Time{})
	h.settle()
	items, _ := h.outbox.List()
	if len(items) != 1 || items[0].Due.Sub(items[0].Created) < h.undoSend() {
		t.Fatalf("outbox %+v", items)
	}
}

// A message already due when its toast shows offers no undo.
func TestSentWhenDue(t *testing.T) {
	h := newHarness(t, false)
	cm := newComposer("a", richtext.NewText("收到"))
	h.inline.Set(cm)
	h.settle()
	h.sent(cm, false, false)(mailout.Item{ID: "late", Account: "a", Subject: "周报", Due: time.Now().Add(-time.Second)}, nil)
	h.settle()
	if h.tt.HasText(locales.Undo()) || h.undoing.Has("late") {
		t.Errorf("undo offered: %q", h.tt.Texts())
	}
}

func TestScheduleSend(t *testing.T) {
	h := newHarness(t, false)
	cm := newComposer("a", richtext.NewText(""))
	cm.to.Set([]string{"lin@example.com"})
	cm.subject.Set("周报")
	h.inline.Set(cm)
	h.settle()
	at := laterTimes(time.Now())[0]
	h.send(cm, at)
	h.settle()
	items, _ := h.outbox.List()
	if len(items) != 1 || !items[0].Due.Equal(at) {
		t.Fatalf("outbox %+v", items)
	}
	if !h.tt.HasText("将在明天 08:00发送") {
		t.Errorf("%q", h.tt.Texts())
	}
	h.nav.Set(navOutbox)
	h.settle()
	if !h.tt.HasText("立即发送") || !strings.Contains(strings.Join(h.tt.Texts(), " "), "定时：明天 08:00") {
		t.Errorf("%q", h.tt.Texts())
	}
	h.shot(t, "scheduled")
	h.tt.Click("立即发送")
	h.settle()
	if items, _ := h.outbox.List(); len(items) != 1 || !items[0].Due.IsZero() {
		t.Errorf("outbox %+v", items)
	}
}

func TestScheduleText(t *testing.T) {
	now := time.Date(2026, 11, 18, 22, 0, 0, 0, time.Local)
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, 11, 18, 23, 30, 0, 0, time.Local), "今天 23:30"},
		{time.Date(2026, 11, 19, 8, 0, 0, 0, time.Local), "明天 08:00"},
		{time.Date(2026, 11, 23, 8, 0, 0, 0, time.Local), "11月23日周一 08:00"},
		{time.Date(2027, 1, 4, 8, 0, 0, 0, time.Local), "2027年1月4日 08:00"},
	} {
		if got := scheduleText(c.at, now); got != c.want {
			t.Errorf("%v: %q, want %q", c.at, got, c.want)
		}
	}
	// A Wednesday's next Monday, and a Monday's the week after.
	if got := laterTimes(now)[2]; got.Weekday() != time.Monday || got.Day() != 23 {
		t.Errorf("monday %v", got)
	}
	if got := laterTimes(time.Date(2026, 11, 23, 9, 0, 0, 0, time.Local))[2]; got.Day() != 30 {
		t.Errorf("monday %v", got)
	}
}

func TestReplyFromAlias(t *testing.T) {
	h := newHarness(t, false)
	h.accounts.List[0].Name = "Aki"
	h.accounts.List[0].Aliases = []config.Identity{{Name: "Aki (work)", Email: "work@example.org"}}
	inbox := h.box("INBOX").ID
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: inbox, UID: 9, MessageID: "x1", Subject: "合同",
		From: store.Address{Name: "Mio", Addr: "mio@work.example"}, Date: time.Now(),
		Recipients: store.Recipients{To: []store.Address{{Addr: "work@example.org"}}, Cc: []store.Address{{Addr: "me@example.org"}, {Addr: "ren@work.example"}}}}})
	h.settings.Categories["mio@work.example"] = "important"
	h.settle()
	h.tt.Click("Mio")
	h.settle()
	h.tt.Key(0, ui.KeyA)
	h.settle()
	cm := h.inline.Peek()
	if cc := cm.cc.Peek(); cm.from != "work@example.org" || len(cc) != 1 || cc[0] != "ren@work.example" {
		t.Fatalf("from %q, cc %q", cm.from, cc)
	}
	h.tt.Click("收件人和主题")
	h.settle()
	if !h.tt.HasText("Aki (work) <work@example.org>") {
		t.Errorf("no sender chosen: %q", h.tt.Texts())
	}
	cm.body.Focus()
	h.settle()
	h.shot(t, "alias")
	h.tt.Type("好的")
	h.tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
	items, _ := h.outbox.List()
	if len(items) != 1 || items[0].From != "work@example.org" {
		t.Fatalf("outbox %+v", items)
	}
	raw, _ := h.outbox.Raw(items[0].ID)
	if !bytes.Contains(raw, []byte("From: \"Aki (work)\" <work@example.org>")) {
		t.Errorf("raw:\n%s", raw)
	}
}

func TestIdentitiesDialog(t *testing.T) {
	h := newHarness(t, false)
	h.editIdentities(h.accounts.List[0])
	h.settle()
	h.idForm.name.Set("秋")
	h.tt.Click("添加别名")
	h.settle()
	h.idForm.aliases.Peek()[0].email.Set("not an address")
	h.tt.Click("保存")
	h.settle()
	if !h.idForm.open.Peek() || h.idForm.err.Peek() == "" {
		t.Fatalf("a wrong address was kept: %+v", h.idForm)
	}
	h.shot(t, "identities")
	h.idForm.aliases.Peek()[0].email.Set(" Work@Example.org ")
	h.tt.Click("保存")
	h.settle()
	acc := h.accounts.List[0]
	if h.idForm.open.Peek() || acc.Name != "秋" || len(acc.Aliases) != 1 || acc.Aliases[0] != (config.Identity{Name: "秋", Email: "work@example.org"}) {
		t.Errorf("account %+v, form %+v", acc, h.idForm)
	}
}

func TestSendTypedAddress(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyR)
	h.settle()
	cm := h.inline.Peek()
	cm.queries[0].Set("bob")
	h.send(cm, time.Time{})
	h.settle()
	if items, _ := h.outbox.List(); len(items) != 0 || !h.tt.HasText("“bob”不是邮件地址。") {
		t.Fatalf("sent with bob: %+v %q", items, h.tt.Texts())
	}
	cm.queries[0].Set("bob@example.com")
	h.send(cm, time.Time{})
	h.settle()
	items, _ := h.outbox.List()
	if len(items) != 1 || !slices.Contains(items[0].Rcpt, "bob@example.com") || !slices.Contains(items[0].Rcpt, "lin@example.com") {
		t.Fatalf("outbox %+v", items)
	}
}

func TestReplyAllKeepsTo(t *testing.T) {
	acc := config.Account{ID: "a", Email: "me@example.org"}
	m := store.Message{From: store.Address{Name: "Mio", Addr: "mio@x"}, Recipients: store.Recipients{
		To: []store.Address{{Addr: "me@example.org"}, {Addr: "bo@x"}}, Cc: []store.Address{{Addr: "ren@x"}}}}
	cm := startFrom(acc, m, replyAll)
	if !slices.Equal(cm.to.Peek(), []string{"Mio <mio@x>", "bo@x"}) || !slices.Equal(cm.cc.Peek(), []string{"ren@x"}) {
		t.Errorf("to %q, cc %q", cm.to.Peek(), cm.cc.Peek())
	}
}

// TestDraftInThread opens the draft of a reply below its thread, as the
// reply being written.
func TestDraftInThread(t *testing.T) {
	h := newHarness(t, false)
	drafts := h.box("Drafts")
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: drafts.ID, UID: 1, MessageID: "d1", Subject: "Re: 本周周报",
		From: store.Address{Addr: "me@example.org"}, Recipients: store.Recipients{To: []store.Address{{Name: "林晓", Addr: "lin@example.com"}}},
		Date: time.Now(), Flags: store.Seen | store.Draft, References: []string{"w1", "w2", "w3"}, InReplyTo: "w3",
		Structure: mailmime.Structure{Text: &mailmime.Part{Path: []int{1}, Type: "text/plain"}}}})
	got, _ := h.store.WithoutBodies(drafts.ID, time.Time{}, 10)
	h.store.SaveBody("a", got[0].ID, store.Body{Text: "写到一半的回复"}, nil, "写到一半的回复", "写到一半的回复")
	h.settle()
	var row store.ThreadRow
	for _, rs := range h.list.rows {
		if r := rs.Peek(); r.Subject == "本周周报" {
			row = r
		}
	}
	if !row.Draft {
		t.Errorf("the row shows no draft: %+v", row)
	}
	h.tt.Click("林晓, 我")
	h.settle()
	h.settle()
	if cm := h.inline.Peek(); cm == nil || cm.messageID != "d1" || !strings.Contains(cm.doc.Text().String(), "写到一半的回复") {
		t.Fatalf("the draft is not below the thread: %+v %q", cm, h.tt.Texts())
	}
	if h.tt.HasText("继续编辑") {
		t.Errorf("the draft shows as a message too: %q", h.tt.Texts())
	}
	h.shot(t, "draft-in-thread")
}

// TestEnterTakesSuggestion takes the first suggestion with Enter alone,
// and marks what is not an address.
func TestEnterTakesSuggestion(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("GitHub")
	h.settle()
	h.tt.Key(0, ui.KeyF)
	h.settle()
	h.tt.Type("lin")
	h.settle()
	h.tt.Advance(time.Second)
	h.settle()
	h.tt.Key(0, ui.KeyEnter)
	h.settle()
	if to := h.inline.Peek().to.Peek(); len(to) != 1 || to[0] != "林晓 <lin@example.com>" {
		t.Fatalf("to %q", to)
	}
	h.tt.Type("bob")
	h.settle()
	h.tt.Advance(time.Second)
	h.settle()
	h.tt.Key(0, ui.KeyEnter)
	h.settle()
	if !h.tt.HasText("“bob”不是邮件地址。") {
		t.Errorf("bob not marked: %q", h.tt.Texts())
	}
	h.shot(t, "bad-address")
	h.tt.Key(0, ui.KeyBackspace)
	h.tt.Type("bo@example.com")
	h.settle()
	h.tt.Key(0, ui.KeyTab)
	h.settle()
	cm := h.inline.Peek()
	if !slices.Contains(cm.to.Peek(), "bo@example.com") {
		t.Errorf("Tab left the address: %q %q", cm.to.Peek(), cm.queries[0].Peek())
	}
	h.discard(cm)
	h.settle()
}

// A name with a comma or a quote, as a field shows it, is an address.
func TestParseTokenOfSpecialName(t *testing.T) {
	for _, a := range []store.Address{{Name: "Doe, Jane", Addr: "jane@example.com"}, {Name: `Bo "B." Li`, Addr: "bo@example.com"},
		{Name: "林晓", Addr: "lin@example.com"}, {Name: "Aki (work)", Addr: "work@example.org"}} {
		tok := addressToken(a)
		got, err := parseToken(tok)
		if err != nil || got.Name != a.Name || got.Address != a.Addr {
			t.Errorf("%q: %v %v", tok, got, err)
		}
	}
}

// Enter while the suggestions of what is typed are still looked up takes
// what is typed, not a suggestion for what was typed before.
func TestTakeTypedWaitsForLookup(t *testing.T) {
	cm := newComposer("a", richtext.NewText(""))
	cm.queries[0].Set("bo@example.com")
	cm.asked, cm.foundFor = "bo@example.com", "lin"
	cm.found.Set([]string{"林晓 <lin@example.com>"})
	list := addresses(nil)
	cm.takeTyped(0, list)
	if !slices.Equal(list.Peek(), []string{"bo@example.com"}) {
		t.Errorf("%q", list.Peek())
	}
}
