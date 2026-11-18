package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
)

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
