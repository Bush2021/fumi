package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

func TestRemoteImages(t *testing.T) {
	h := newHarness(t, false)
	m := store.Message{ID: 1, From: store.Address{Addr: "news@shop.example"}}
	if !h.showsRemote(&h.reader, m) {
		t.Error("remote images ask by default")
	}
	h.nav.Set(navSettings)
	h.settle()
	h.shot(t, "settings-remote")
	// The switch is at the end of the row its label starts.
	r, ok := h.tt.Find("自动显示远程图片")
	if !ok {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.tt.ClickAt(ui.Point{X: 1214, Y: r.Y + r.H})
	h.settle()
	if !h.settings.AskRemote || h.showsRemote(&h.reader, m) {
		t.Errorf("switched off: ask %v, shows %v", h.settings.AskRemote, h.showsRemote(&h.reader, m))
	}
	h.settings.RemoteFrom = []string{"news@shop.example"}
	if !h.showsRemote(&h.reader, m) {
		t.Error("a sender always shown asks")
	}
}

func TestSaveAttachment(t *testing.T) {
	h := newHarness(t, false)
	f := h.fake()
	f.parts["invoice-2026-11.pdf"] = []byte("%PDF-1.7")
	path := filepath.Join(t.TempDir(), "saved.pdf")
	var asked string
	h.askSavePath = func(o mygo.SaveDialogOptions) (string, error) {
		asked = o.DefaultPath
		return path, nil
	}
	h.tt.Click("Fastmail")
	h.settle()
	if err := h.tt.Click("另存为 invoice-2026-11.pdf"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.settle()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "%PDF-1.7" || asked != "invoice-2026-11.pdf" {
		t.Errorf("saved %q, %v, asked %q", b, err, asked)
	}
	if !h.tt.HasText("已保存到 " + path) {
		t.Errorf("%q", h.tt.Texts())
	}
}

// A file a row of the list shows is saved from there, the conversation
// left closed.
func TestSaveFileFromRow(t *testing.T) {
	h := newHarness(t, false)
	f := h.fake()
	f.parts["receipt-2026-11.pdf"] = []byte("%PDF-1.4")
	path := filepath.Join(t.TempDir(), "saved.pdf")
	var asked string
	h.askSavePath = func(o mygo.SaveDialogOptions) (string, error) {
		asked = o.DefaultPath
		return path, nil
	}
	if err := h.tt.Click("另外 1 个附件：打开或另存为"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.settle()
	if err := h.tt.ChooseMenuItem("receipt-2026-11.pdf", "另存为…"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Menu())
	}
	h.settle()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "%PDF-1.4" || asked != "receipt-2026-11.pdf" {
		t.Errorf("saved %q, %v, asked %q", b, err, asked)
	}
	if !h.tt.HasText("选一封邮件来读") {
		t.Errorf("the conversation opened: %q", h.tt.Texts())
	}
}

// TestQuoteTrimmed hides the quotation a reply ends with until asked.
func TestQuoteTrimmed(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("林晓, 我")
	h.settle()
	if h.tt.HasText("这周完成了同步引擎和缓存。") {
		t.Fatalf("the quotation shows: %q", h.tt.Texts())
	}
	if err := h.tt.Click("显示引用的文字"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tt.HasText("这周完成了同步引擎和缓存。") {
		t.Errorf("the quotation does not show: %q", h.tt.Texts())
	}
}

// TestRowActions acts from the buttons over a row hovered, which leaves
// the thread open as it was.
func TestRowActions(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("GitHub")
	h.settle()
	open := h.reader.thread.Peek()
	r, ok := h.tt.Find("Fastmail")
	if !ok {
		t.Fatal("no Fastmail")
	}
	h.tt.MoveTo(ui.Point{X: r.X + r.W + 40, Y: r.Y + r.H})
	h.settle()
	h.shot(t, "row-hover")
	// The row's own 归档, not the toolbar's, the first of the buttons at the
	// row's end, a fixed way from its sender.
	h.tt.ClickAt(ui.Point{X: r.X + 186, Y: r.Y + 10})
	h.settle()
	if h.tt.HasText("Fastmail") || h.reader.thread.Peek() != open {
		t.Errorf("archived %v, open %d not %d", h.tt.HasText("Fastmail"), h.reader.thread.Peek(), open)
	}
}

// An HTML message takes the theme's colors: in the dark theme its text
// is light.
func TestMailTheme(t *testing.T) {
	for _, th := range []*ui.Theme{ui.LightTheme(), ui.DarkTheme()} {
		got := mailTheme(th)
		if got.Text != css(th.Text) || got.Page != css(th.Background) || got.Dark != th.Dark {
			t.Errorf("dark=%v: got %+v, want the theme's text %s on %s", th.Dark, got, css(th.Text), css(th.Background))
		}
		if th.Dark && th.Text.R < 128 {
			t.Errorf("the dark theme's text is %s", css(th.Text))
		}
	}
}

func TestNewerAndOlder(t *testing.T) {
	h := newHarness(t, false)
	threads := h.list.threads.Peek()
	if len(threads) < 2 {
		t.Fatalf("threads %v", threads)
	}
	h.list.choose(threads[0])
	h.settle()
	if err := h.tt.Click("较旧"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.list.chosen.Peek() != threads[1] || h.list.opened.Peek() != threads[1] {
		t.Fatalf("older chose %d and opened %d, want %d", h.list.chosen.Peek(), h.list.opened.Peek(), threads[1])
	}
	h.shot(t, "thread-steps")
	h.tt.Click("较新")
	h.settle()
	if h.list.opened.Peek() != threads[0] {
		t.Errorf("newer opened %d, want %d", h.list.opened.Peek(), threads[0])
	}
}

func TestGoToKeys(t *testing.T) {
	h := newHarness(t, false)
	for _, c := range []struct {
		key  ui.Key
		role string
	}{{ui.KeyT, store.RoleSent}, {ui.KeyD, store.RoleDrafts}, {ui.KeyA, store.RoleArchive}, {ui.KeyI, store.RoleInbox}} {
		h.tt.Key(0, ui.KeyG)
		h.tt.Key(0, c.key)
		h.settle()
		if b, _ := h.mailbox(h.nav.Peek()); b.Role != c.role {
			t.Errorf("G then %v chose %q, of %q", c.key, h.nav.Peek(), b.Role)
		}
	}
	// S alone stars, as before.
	first := h.list.threads.Peek()[0]
	h.list.choose(first)
	h.settle()
	nav := h.nav.Peek()
	h.tt.Key(0, ui.KeyS)
	h.settle()
	if h.nav.Peek() != nav || !h.list.rowOf(first).Flagged {
		t.Errorf("S went to %q, starred %v", h.nav.Peek(), h.list.rowOf(first).Flagged)
	}
}
