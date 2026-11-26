package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"

	"github.com/Bush2021/fumi/internal/store"
)

func TestRemoteImages(t *testing.T) {
	h := newHarness(t, false)
	m := store.Message{ID: 1, From: store.Address{Addr: "news@shop.example"}}
	if !h.showsRemote(m) {
		t.Error("remote images ask by default")
	}
	h.nav = navSettings
	h.settle()
	h.shot(t, "settings-remote")
	// The switch is at the end of the row its label starts.
	r, ok := h.tt.Find("自动显示远程图片")
	if !ok {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.tt.ClickAt(1214, r.Y+r.H)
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
