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
	if !h.showsRemote(m) {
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
	if !h.settings.AskRemote || h.showsRemote(m) {
		t.Errorf("switched off: ask %v, shows %v", h.settings.AskRemote, h.showsRemote(m))
	}
	h.settings.RemoteFrom = []string{"news@shop.example"}
	if !h.showsRemote(m) {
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
