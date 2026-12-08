package app

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
)

// replying opens a reply to 林晓's thread, its editor focused.
func replying(t *testing.T, h *harness) *composer {
	t.Helper()
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyR)
	h.settle()
	cm := h.inline.Peek()
	if cm == nil {
		t.Fatal("no composer")
	}
	return cm
}

// outboxMessage reads the one message of the outbox.
func outboxMessage(t *testing.T, h *harness) (*mailmime.Raw, string, string) {
	t.Helper()
	items, _ := h.outbox.List()
	if len(items) != 1 {
		t.Fatalf("outbox %+v", items)
	}
	raw, _ := h.outbox.Raw(items[0].ID)
	r, err := mailmime.ParseRaw(raw)
	if err != nil || r.Structure.HTML == nil || r.Structure.Text == nil {
		t.Fatalf("message %v:\n%s", err, raw)
	}
	return r, strings.ReplaceAll(r.Text(*r.Structure.Text), "\r\n", "\n"), r.Text(*r.Structure.HTML)
}

func pngOf(t *testing.T, w, h int) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestFormatToolbar(t *testing.T) {
	h := newHarness(t, false)
	cm := replying(t, h)
	h.tt.Click("格式")
	cm.body.Focus()
	h.settle()
	h.tt.Type("hello world")
	h.tt.Key(ui.Cmd, ui.KeyA)
	if err := h.tt.Click("粗体"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.tt.Key(0, ui.KeyEnd)
	h.tt.Key(ui.Ctrl, ui.KeyEnd)
	h.tt.Click("项目符号")
	h.settle()
	h.shot(t, "format")
	h.tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
	_, _, html := outboxMessage(t, h)
	if !strings.Contains(html, "<b>hello world</b>") || !strings.Contains(html, "<ul>") {
		t.Errorf("html %q", html)
	}
}

func TestLinkPopover(t *testing.T) {
	h := newHarness(t, false)
	cm := replying(t, h)
	h.tt.Key(ui.Cmd, ui.KeyK)
	h.settle()
	if !cm.bar.linkOpen.Peek() || !cm.bar.withText.Peek() {
		t.Fatalf("no link popover: %+v", cm.bar)
	}
	if h.palette.open.Peek() {
		t.Error("Ctrl+K in the editor opened the palette")
	}
	h.shot(t, "link")
	h.tt.Type("Fumi")
	h.tt.Key(0, ui.KeyTab)
	h.tt.Type("fumi.dev")
	h.tt.Key(0, ui.KeyEnter)
	h.settle()
	text := cm.doc.Text()
	if cm.bar.linkOpen.Peek() || !strings.HasPrefix(text.String(), "Fumi") || text.AttributesAt(0).Link != "https://fumi.dev" {
		t.Fatalf("link %q %q open %v", text.String(), text.AttributesAt(0).Link, cm.bar.linkOpen.Peek())
	}
	h.tt.Type(" ok")
	h.settle()
	if strings.HasPrefix(text.String(), "Fumi ok") && cm.doc.Text().AttributesAt(5).Link != "" {
		t.Error("typing after the link goes on with it")
	}
	if got := linkTarget("lin@example.com"); got != "mailto:lin@example.com" {
		t.Errorf("mail link %q", got)
	}
}

func TestSignature(t *testing.T) {
	h := newHarness(t, false)
	h.accounts.List[0].Signature = "<p>Kaede · Fumi</p>"
	h.accounts.List = append(h.accounts.List,
		config.Account{ID: "b", Email: "b@kaede.dev", Signature: "<p><b>B</b> 签名</p>"},
		config.Account{ID: "c", Email: "c@kaede.dev"})
	cm := replying(t, h)
	if got := cm.doc.Text().String(); got != "\n\nKaede · Fumi" {
		t.Fatalf("signed %q", got)
	}
	if a, z := cm.doc.Selection(); a != 0 || z != 0 {
		t.Errorf("caret at %d-%d", a, z)
	}
	if body := strings.TrimSuffix(cm.doc.Text().String(), cm.sig); strings.TrimSpace(body) != "" {
		t.Errorf("signature counts as text: %q", body)
	}
	h.tt.Type("好的")
	h.settle()

	cm.account = "b"
	h.resign(cm)
	if got := cm.doc.Text().String(); got != "好的\n\nB 签名" {
		t.Errorf("signature of b %q", got)
	}
	cm.account = "c"
	h.resign(cm)
	if got := cm.doc.Text().String(); got != "好的" {
		t.Errorf("no signature for c %q", got)
	}
	cm.account = "a"
	h.resign(cm)
	if got := cm.doc.Text().String(); got != "好的\n\nKaede · Fumi" {
		t.Errorf("signature of a again %q", got)
	}
	h.tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
	_, text, _ := outboxMessage(t, h)
	if !strings.HasPrefix(text, "好的\n\nKaede · Fumi\n\n") || !strings.Contains(text, "写道：") {
		t.Errorf("text %q", text)
	}

	// An edited signature stays as the user left it.
	cm = replying(t, h)
	h.tt.Key(ui.Ctrl, ui.KeyEnd)
	h.tt.Type("!")
	h.settle()
	cm.account = "b"
	h.resign(cm)
	if got := cm.doc.Text().String(); got != "\n\nKaede · Fumi!" {
		t.Errorf("edited signature replaced: %q", got)
	}
}

func TestSignatureDialog(t *testing.T) {
	h := newHarness(t, false)
	h.editSignature(h.accounts.List[0])
	h.settle()
	h.tt.Type("Kaede")
	h.tt.Key(ui.Cmd, ui.KeyA)
	h.tt.Key(ui.Cmd, ui.KeyB)
	h.settle()
	h.shot(t, "signature")
	if err := h.tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.sigForm.open.Peek() || h.accounts.List[0].Signature != "<p><b>Kaede</b></p>" {
		t.Errorf("signature %q", h.accounts.List[0].Signature)
	}
}

func TestInlineImage(t *testing.T) {
	h := newHarness(t, false)
	cm := replying(t, h)
	h.tt.Type("看图：")
	h.tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngOf(t, 1280, 640)))))
	h.tt.Key(ui.Cmd, ui.KeyV)
	h.settle()
	imgs := cm.inlineImages()
	if len(imgs) != 1 {
		t.Fatalf("pictures %d, err %q", len(imgs), cm.err)
	}
	at := cm.doc.Text().AttributesAt(3).Attachment
	if at == nil || at.Width != maxInlineWidth || at.Height != maxInlineWidth/2 || at.Image == nil {
		t.Fatalf("attachment %+v", at)
	}
	h.shot(t, "inline-image")

	// Text pastes as text, even with a picture beside it.
	h.tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.Text, []byte("文字")), transfer.Bytes(transfer.PNG, pngOf(t, 4, 4)))))
	h.tt.Key(ui.Cmd, ui.KeyV)
	h.settle()
	if len(cm.inlineImages()) != 1 || !strings.Contains(cm.doc.Text().String(), "文字") {
		t.Errorf("text paste %q", cm.doc.Text().String())
	}

	// A picture dropped on the composer goes in the text; another file is
	// attached.
	dir := t.TempDir()
	pic, doc := filepath.Join(dir, "photo.png"), filepath.Join(dir, "notes.txt")
	os.WriteFile(pic, pngOf(t, 20, 10), 0o600)
	os.WriteFile(doc, []byte("x"), 0o600)
	r, ok := h.tt.Find("正文")
	if !ok {
		t.Fatal("no editor")
	}
	h.tt.DropFiles(r.Center(), pic, doc)
	h.settle()
	if n := len(cm.inlineImages()); n != 2 || len(cm.files.Peek()) != 1 || cm.files.Peek()[0].name != "notes.txt" {
		t.Errorf("after the drop: %d pictures, files %+v, err %q", n, cm.files.Peek(), cm.err.Peek())
	}

	done := make(chan struct{})
	h.saveLocal(cm, true, done)
	<-done
	back, err := h.loadDraft(store.Message{Account: "a", MessageID: cm.messageID})
	if err != nil {
		t.Fatal(err)
	}
	if got := back.inlineImages(); len(got) != 2 || !bytes.Equal(got[0].data, imgs[0].data) || got[0].cid != imgs[0].cid {
		t.Errorf("draft's pictures %+v", got)
	}

	cid := imgs[0].cid
	h.tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
	m, _, html := outboxMessage(t, h)
	if len(m.Structure.Related) != 2 || m.Structure.Related[0].ContentID != cid || !strings.Contains(html, `src="cid:`+cid+`"`) {
		t.Errorf("related %+v html %q", m.Structure.Related, html)
	}
	if !strings.Contains(html, `width="640"`) {
		t.Errorf("no width: %q", html)
	}
}
