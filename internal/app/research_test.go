package app

import (
	"errors"
	"slices"
	"testing"
	"time"

	"image/png"
	"os"
	"path/filepath"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
)

// A row shows the files of its thread and the sign-in code its mail
// gives, which a click copies.
func TestRowChips(t *testing.T) {
	h := newHarness(t, false)
	inbox := h.box("INBOX")
	if err := h.store.AddMessages([]store.Message{{Account: "a", Mailbox: inbox.ID, UID: 40, MessageID: "code1", Subject: "Your sign-in code",
		From: store.Address{Name: "Acme", Addr: "accounts@acme.example"}, Date: time.Now().Add(-5 * time.Minute),
		Snippet:   "Your code is 482913. It expires in 10 minutes.",
		Structure: mailmime.Structure{Text: &mailmime.Part{Path: []int{1}, Type: "text/plain"}}}}); err != nil {
		t.Fatal(err)
	}
	h.settings.Categories["accounts@acme.example"] = "important"
	h.reload()
	h.settle()
	for _, want := range []string{"482913", "invoice-2026-11.pdf", "+1"} {
		if !h.tt.HasText(want) {
			t.Fatalf("no %q: %q", want, h.tt.Texts())
		}
	}
	h.shot(t, "row-chips")
	if err := h.tt.Click("复制验证码 482913"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if got := h.tt.Clipboard(); got != "482913" {
		t.Errorf("clipboard %q", got)
	}
	if !h.tt.HasText("已复制验证码") {
		t.Errorf("no toast: %q", h.tt.Texts())
	}
}

// An account whose server can't be reached says so in its section of the
// sidebar, with a button that tries again; one whose sign-in failed
// offers its server settings.
func TestAccountTrouble(t *testing.T) {
	h := newHarness(t, false)
	f := h.fake()
	h.settle()
	if h.tt.HasText("重试") {
		t.Fatal("trouble while the account is fine")
	}
	h.engines["a"].status.Set(backend.Status{State: backend.Offline, Err: errors.New("dial tcp: i/o timeout")})
	h.settle()
	if err := h.tt.Click("重试"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.settle()
	if f.wakes != 1 {
		t.Errorf("wakes %d", f.wakes)
	}
	h.shot(t, "account-offline")
	h.engines["a"].status.Set(backend.Status{State: backend.Failed, Err: errors.New("AUTHENTICATIONFAILED")})
	h.settle()
	if h.tt.HasText("重试") || !h.tt.HasText("登录失败") {
		t.Fatalf("failed sign-in: %q", h.tt.Texts())
	}
	h.shot(t, "account-failed")
	h.engines["a"].status.Set(backend.Status{State: backend.Ready})
	h.settle()
	if h.tt.HasText("登录失败") {
		t.Errorf("trouble stays: %q", h.tt.Texts())
	}
}

// An account's short name shows beside its mail in lists of every
// account's.
func TestShortName(t *testing.T) {
	h := newHarness(t, false)
	h.accounts.List = append(h.accounts.List, config.Account{ID: "b", Email: "aki@work.example", Username: "aki", Color: config.Colors[1]})
	h.shownAccounts.Notify()
	boxes, err := h.store.SetMailboxes("b", []store.Mailbox{{Name: "INBOX", Role: store.RoleInbox}})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.AddMessages([]store.Message{{Account: "b", Mailbox: boxes[0].ID, UID: 1, MessageID: "b1", Subject: "Design review",
		From: store.Address{Name: "Mio", Addr: "mio@work.example"}, Date: time.Now().Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	h.settings.Categories["mio@work.example"] = "important"
	h.nav.Set(navSettings)
	h.settle()
	if err := h.tt.Click("简称"); err != nil {
		t.Fatal(err)
	}
	h.tt.Type("个人")
	h.tt.Key(0, ui.KeyEnter)
	h.settle()
	if acc, _ := h.account("a"); acc.Short != "个人" {
		t.Fatalf("short %q", acc.Short)
	}
	h.shot(t, "settings-short")
	h.setAccountShort("b", "工作")
	h.choose(navUnified)
	h.settle()
	if !h.tt.HasText("工作") || !h.tt.HasText("个人") {
		t.Fatalf("no short names: %q", h.tt.Texts())
	}
	h.shot(t, "short-name")
	h.choose("m" + itoa(h.box("INBOX").ID))
	h.settle()
	if h.tt.HasText("个人") {
		t.Errorf("a short name in the account's own list: %q", h.tt.Texts())
	}
}

// Each message's header has a reply button, which answers that message.
func TestReplyFromHeader(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("林晓, 我")
	h.settle()
	// The first message, collapsed, opens.
	h.tt.Click("这周完成了同步引擎和缓存，下周开始做界面。")
	h.settle()
	h.shot(t, "header-reply")
	msgs := h.reader.msgs.Peek()
	h.replyMessage(msgs[0], replyOne)
	h.settle()
	cm := h.inline.Peek()
	if cm == nil || cm.inReplyTo != "w1" {
		t.Fatalf("composer %+v", cm)
	}
}

// Ctrl+F finds text in the thread open, and Ctrl+= and Ctrl+- size its
// messages, which a button of the toolbar puts back.
func TestFindAndZoom(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(ui.Cmd, ui.KeyF)
	h.settle()
	h.tt.Type("分词")
	h.settle()
	n := 0
	for _, k := range h.reader.found.Peek() {
		n += k
	}
	if n != 1 {
		t.Fatalf("found %v", h.reader.found.Peek())
	}
	h.shot(t, "find")
	// With the bar open and the keyboard elsewhere, Ctrl+F goes back to
	// the field, with its words chosen.
	if err := h.tt.Click("回复"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.tt.Key(ui.Cmd, ui.KeyF)
	h.settle()
	h.tt.Type("搜索")
	h.settle()
	if q := h.reader.query.Peek(); q != "搜索" {
		t.Errorf("Ctrl+F again finds %q", q)
	}
	h.tt.Key(0, ui.KeyEscape)
	h.settle()
	h.tt.Key(ui.Cmd, ui.KeyEqual)
	h.tt.Key(ui.Cmd, ui.KeyEqual)
	h.settle()
	if z := h.reader.zoom.Peek(); z != 1.25 {
		t.Fatalf("zoom %v", z)
	}
	h.shot(t, "zoom")
	if err := h.tt.Click("125%"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.settle()
	if z := h.reader.zoom.Peek(); z != 1 || h.tt.HasText("125%") {
		t.Errorf("zoom %v", z)
	}
	h.tt.Key(ui.Cmd, ui.KeyMinus)
	h.settle()
	if z := h.reader.zoom.Peek(); !slices.Contains(zoomSteps, z) || z >= 1 {
		t.Errorf("zoom out %v", z)
	}
}

// Find opens the folded messages that have the text, and folds them back
// as it closes.
func TestFindOpensFolded(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("林晓, 我")
	h.settle()
	var first int64
	for _, m := range h.reader.msgs.Peek() {
		if m.MessageID == "w1" {
			first = m.ID
		}
	}
	if first == 0 || h.reader.open.PeekHas(first) {
		t.Fatalf("the first message is not folded: %v", h.reader.open.PeekKeys())
	}
	h.tt.Key(ui.Cmd, ui.KeyF)
	h.settle()
	h.tt.Type("详细记录")
	h.settle()
	if !h.reader.open.PeekHas(first) || h.reader.found.Peek()[first] != 1 {
		t.Fatalf("open %v, found %v", h.reader.open.PeekKeys(), h.reader.found.Peek())
	}
	h.tt.Key(0, ui.KeyEscape)
	h.settle()
	if h.reader.open.PeekHas(first) {
		t.Errorf("the message stayed open after find closed")
	}
}

// A thread opens in a window of its own with a reader of its own: its
// messages show, and find and zoom there leave the main window's alone.
func TestThreadApart(t *testing.T) {
	h := newHarness(t, false)
	inbox := h.box("INBOX")
	var thread int64
	for _, id := range h.list.threads.Peek() {
		if h.list.rowOf(id).Subject == "本周周报" {
			thread = id
		}
	}
	tw := h.newApart("a", thread, inbox.ID)
	h.settle()
	tt := ui.NewTesterWith(func() {
		kit.Apply()
		h.apartView(tw)
	}, 820, 760, ui.TesterOptions{})
	tt.SetTitleBar(ui.TitleBar{Height: 32, Right: 138, Bottom: 32})
	settle := func() {
		h.settle()
		tt.Advance(time.Second)
		tt.Frame()
	}
	settle()
	if !tt.HasText("本周周报") || !tt.HasText("好的，那我先把搜索的中文分词做完。") {
		t.Fatalf("window apart: %q", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyF)
	settle()
	tt.Type("分词")
	settle()
	if n := tw.r.found.Peek(); len(n) == 0 || h.reader.finding.Peek() {
		t.Errorf("find apart %v, main finding %v", n, h.reader.finding.Peek())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Key(ui.Cmd, ui.KeyEqual)
	settle()
	if tw.r.zoom.Peek() != 1.1 || h.reader.zoom.Peek() != 1 {
		t.Errorf("zoom apart %v, main %v", tw.r.zoom.Peek(), h.reader.zoom.Peek())
	}
	if dir := os.Getenv("FUMI_SHOTS"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "apart.png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, tt.Image())
		f.Close()
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once: %q", u)
	}
}
