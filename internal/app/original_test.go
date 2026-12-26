package app

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

func TestMessageMenu(t *testing.T) {
	h := newHarness(t, false)
	f := h.fake()
	h.tt.Click("Fastmail")
	h.settle()
	m := h.reader.msgs.Peek()[0]
	raw := "From: billing@fastmail.com\r\nSubject: Your November invoice\r\n\r\nThanks\r\n"
	f.raw[m.ID] = []byte(raw)
	if err := h.tt.Click("更多操作"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.tt.Frame()
	if menu := h.tt.Menu(); !slices.Equal(menu, []string{"回复", "回复全部", "转发", "-", "显示原始邮件", "存为 .eml…", "打印…", "-", "为 Fastmail 建规则…", "屏蔽 Fastmail…"}) {
		t.Fatalf("menu %q", menu)
	}
	h.shot(t, "message-menu")
	path := filepath.Join(t.TempDir(), "saved.eml")
	var asked string
	h.askSavePath = func(o mygo.SaveDialogOptions) (string, error) {
		asked = o.DefaultPath
		return path, nil
	}
	if err := h.tt.ChooseMenuItem("存为 .eml…"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if b, err := os.ReadFile(path); err != nil || string(b) != raw || asked != "Your November invoice.eml" {
		t.Errorf("saved %q, %v, asked %q", b, err, asked)
	}
	checkReceived(t, path)

	o := newOriginal(m)
	h.loadOriginal(o, h.post)
	tt := ui.NewTesterWith(func() {
		kit.Apply()
		h.originalView(o)
	}, 860, 720, ui.TesterOptions{})
	h.settle()
	tt.Frame()
	if string(o.raw) != raw || o.state.Buffer == nil || !strings.Contains(o.state.Buffer.String(), "Thanks") {
		t.Fatalf("original %q %q", o.raw, o.err.Peek())
	}
	if dir := os.Getenv("FUMI_SHOTS"); dir != "" {
		out, _ := os.Create(filepath.Join(dir, "original.png"))
		png.Encode(out, tt.Image())
		out.Close()
	}
}

func TestPrintPage(t *testing.T) {
	m := store.Message{Subject: "Q3 <plan>", From: store.Address{Name: "林晓", Addr: "lin@example.com"},
		Recipients: store.Recipients{To: []store.Address{{Addr: "me@example.org"}}}}
	page := printPage(m, store.Body{Text: "a < b\n\nsecond line"}, false)
	for _, want := range []string{"<h1>Q3 &lt;plan&gt;</h1>", "发件人：林晓 &lt;lin@example.com&gt;", "收件人：me@example.org", "a &lt; b", "html{overflow:visible}"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in %s", want, page)
		}
	}
	if strings.Contains(page, "抄送") {
		t.Errorf("cc without recipients: %s", page)
	}
}
