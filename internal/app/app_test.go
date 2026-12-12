package app

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/store"
)

// harness is an app over a cache of made-up mail, whose main thread is the
// test's.
type harness struct {
	*App
	queue chan func()
	tt    *ui.Tester
}

func newHarness(t *testing.T, dark bool) *harness {
	t.Helper()
	dir := t.TempDir()
	// Drafts written in the background are done before dir goes.
	t.Cleanup(draftWrites.pending.Wait)
	st, err := store.Open(filepath.Join(dir, "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	accounts, _ := config.Load(dir)
	accounts.List = []config.Account{{ID: "a", Email: "me@example.org", Username: "me", Color: config.Colors[0], IMAP: config.Server{Host: "mail.example.org", Port: 993, Security: config.TLS}}}
	settings, _ := config.LoadSettings(dir)
	// The tests of actions want every thread in one tab; TestCategories
	// clears this.
	settings.Categories = map[string]string{"notifications@github.com": "important", "billing@fastmail.com": "important", "peter@golangweekly.com": "important"}
	h := &harness{queue: make(chan func(), 256)}
	outbox, err := mailout.OpenOutbox(filepath.Join(dir, "outbox"))
	if err != nil {
		t.Fatal(err)
	}
	h.App = newApp(st, outbox, accounts, settings, dir)
	h.draftsDir = filepath.Join(dir, "drafts")
	h.templates, _ = config.LoadTemplates(dir)
	h.post = func(fn func()) { h.queue <- fn }
	seed(t, st)
	st.OnChange(func(store.Change) { h.changed() })
	h.reload()
	// FUMI_SHOTS_SIZE (as "1120x640") renders the README's pictures:
	// a smaller window at twice the pixels.
	width, height := float32(1280), float32(800)
	size := os.Getenv("FUMI_SHOTS_SIZE")
	if size != "" {
		fmt.Sscanf(size, "%fx%f", &width, &height)
	}
	h.tt = ui.NewTesterWith(h.view, width, height, ui.TesterOptions{Dark: dark})
	h.tt.SetTitleBar(ui.TitleBar{Height: 32, Right: 138, Bottom: 32})
	if size != "" {
		h.tt.SetScale(2)
	}
	t.Cleanup(func() {
		if u := h.tt.Untracked(); len(u) > 0 {
			t.Errorf("signals read once: %q", u)
		}
		if s := h.tt.StaticEffects(); len(s) > 0 {
			t.Errorf("effects that read no signal: %q", s)
		}
	})
	h.settle()
	return h
}

// settle runs what the goroutines post until they post no more, and the
// frames that follows.
func (h *harness) settle() {
	for {
		h.tt.Frame()
		select {
		case fn := <-h.queue:
			fn()
		case <-time.After(300 * time.Millisecond):
			h.tt.Advance(time.Second)
			h.tt.Frame()
			return
		}
	}
}

func seed(t *testing.T, st *store.Store) {
	boxes, err := st.SetMailboxes("a", []store.Mailbox{
		{Name: "INBOX", Role: store.RoleInbox}, {Name: "Sent", Role: store.RoleSent}, {Name: "Archive", Role: store.RoleArchive},
		{Name: "Trash", Role: store.RoleTrash}, {Name: "Junk", Role: store.RoleJunk}, {Name: "Projects", Delim: "/"}, {Name: "Projects/Fumi", Delim: "/"},
		{Name: "Drafts", Role: store.RoleDrafts},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := map[string]int64{}
	for _, b := range boxes {
		id[b.Name] = b.ID
	}
	now := time.Now()
	msg := func(box string, uid uint32, mid, subj, name, addr, snippet string, ago time.Duration, f store.Flags, refs ...string) store.Message {
		return store.Message{Account: "a", Mailbox: id[box], UID: uid, MessageID: mid, Subject: subj, From: store.Address{Name: name, Addr: addr},
			Recipients: store.Recipients{To: []store.Address{{Name: "Aki", Addr: "me@example.org"}}}, Date: now.Add(-ago), Flags: f,
			Snippet: snippet, References: refs, Structure: mailmime.Structure{Text: &mailmime.Part{Path: []int{1}, Type: "text/plain"}}}
	}
	msgs := []store.Message{
		msg("INBOX", 1, "w1", "本周周报", "林晓", "lin@example.com", "这周完成了同步引擎和缓存，下周开始做界面。", 50*time.Hour, store.Seen),
		msg("Sent", 1, "w2", "Re: 本周周报", "Aki", "me@example.org", "收到，界面部分我来看。", 49*time.Hour, store.Seen, "w1"),
		msg("INBOX", 2, "w3", "Re: 本周周报", "林晓", "lin@example.com", "好的，那我先把搜索的中文分词做完。", 3*time.Hour, 0, "w1", "w2", store.GmailThread+"t1"),
		msg("INBOX", 3, "g1", "[Bush2021/fumi] Add the reader (#12)", "GitHub", "notifications@github.com", "@aki requested your review on this pull request.", 30*time.Minute, 0),
		msg("INBOX", 4, "n1", "Your November invoice", "Fastmail", "billing@fastmail.com", "Thanks for using Fastmail. Your invoice for November is attached.", 26*time.Hour, store.Seen|store.Flagged),
		msg("INBOX", 5, "n2", "Weekly digest: Go 1.27.4 released", "Golang Weekly", "peter@golangweekly.com", "Go 1.27.4 fixes security issues in net/http and crypto/tls.", 8*24*time.Hour, store.Seen),
	}
	msgs[3].Kind = store.KindAutomated
	msgs[5].Kind = store.KindBulk
	msgs[4].Structure.Attachments = []mailmime.Part{
		{Path: []int{2}, Type: "application/pdf", Name: "invoice-2026-11.pdf", Size: 48213},
		{Path: []int{3}, Type: "application/pdf", Name: "receipt-2026-11.pdf", Size: 20480},
	}
	if err := st.AddMessages(msgs); err != nil {
		t.Fatal(err)
	}
	all, _ := st.WithoutBodies(id["INBOX"], time.Time{}, 100)
	sent, _ := st.WithoutBodies(id["Sent"], time.Time{}, 100)
	bodies := map[string]string{
		"w1": "大家好，\n\n这周完成了同步引擎和缓存，下周开始做界面。详细记录见 https://example.com/notes/42 。\n\n林晓",
		"w2": "收到，界面部分我来看。\n\n> 这周完成了同步引擎和缓存，下周开始做界面。",
		"w3": "好的，那我先把搜索的中文分词做完。\n\n> 收到，界面部分我来看。\n>> 这周完成了同步引擎和缓存。",
	}
	for _, m := range append(all, sent...) {
		if text, ok := bodies[m.MessageID]; ok {
			if err := st.SaveBody("a", m.ID, store.Body{Text: text}, nil, m.Snippet, text); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// clickWith clicks s with mods held.
func (h *harness) clickWith(mods ui.Modifiers, s string) error {
	h.tt.HoldModifiers(mods)
	defer h.tt.HoldModifiers(0)
	return h.tt.Click(s)
}

// shot writes the window to FUMI_SHOTS, and again in each language of
// FUMI_SHOTS_LANG (as "en"), as name.en.png.
func (h *harness) shot(t *testing.T, name string) {
	dir := os.Getenv("FUMI_SHOTS")
	if dir == "" {
		return
	}
	write := func(name string) {
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		png.Encode(f, h.tt.Image())
	}
	write(name)
	for lang := range strings.FieldsSeq(os.Getenv("FUMI_SHOTS_LANG")) {
		testLocale.Store(lang)
		h.tt.SetLocale(lang)
		// Controls whose size follows their labels animate to it.
		h.tt.Advance(time.Second)
		write(name + "." + lang)
		testLocale.Store("zh-Hans")
		h.tt.SetLocale("zh-Hans")
		h.tt.Advance(time.Second)
	}
}

func TestMailbox(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h := newHarness(t, dark)
		suffix := "-light"
		if dark {
			suffix = "-dark"
		}
		if !h.tt.HasText("收件箱") || !h.tt.HasText("林晓, 我") {
			t.Fatalf("texts %q", h.tt.Texts())
		}
		h.shot(t, "inbox"+suffix)
		if err := h.tt.Click("林晓, 我"); err != nil {
			t.Fatal(err)
		}
		h.settle()
		if !h.tt.HasText("好的，那我先把搜索的中文分词做完。") {
			t.Fatalf("the thread did not open: %q", h.tt.Texts())
		}
		h.shot(t, "thread"+suffix)
	}
}

func TestSearch(t *testing.T) {
	h := newHarness(t, false)
	if err := h.tt.Click("搜索邮件"); err != nil {
		t.Fatal(err)
	}
	h.tt.Type("发票 OR invoice")
	h.tt.Advance(time.Second)
	h.settle()
	h.tt.Type("")
	h.search("invoice")
	h.settle()
	if !h.tt.HasText("Your November invoice") || h.tt.HasText("本周周报") {
		t.Fatalf("results %q", h.tt.Texts())
	}
	h.shot(t, "search")
}

func TestSettings(t *testing.T) {
	h := newHarness(t, false)
	h.nav.Set(navSettings)
	h.settle()
	if !h.tt.HasText("me@example.org") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.shot(t, "settings")
	h.form.start()
	h.settle()
	h.shot(t, "add-account")
}

func TestAbout(t *testing.T) {
	h := newHarness(t, false)
	shown := 0
	h.About = About{Version: "0.1.0", Licenses: "licenses.txt", Updates: func() { shown++ }, Logs: t.TempDir()}
	h.nav.Set(navSettings)
	h.settle()
	for range 5 {
		h.tt.Scroll(ui.Point{X: 800, Y: 400}, 0, 2000)
	}
	h.settle()
	if !h.tt.HasText("0.1.0") || !h.tt.HasText("第三方许可") || !h.tt.HasText("打开日志文件夹") {
		t.Fatalf("%q", h.tt.Texts())
	}
	if shown != 1 {
		t.Errorf("the updates shown %d times", shown)
	}
	if err := h.tt.Click("复制"); err != nil {
		t.Fatal(err)
	}
	if got := h.diagnostics(); !strings.Contains(got, "- App: Fumi 0.1.0") || strings.Contains(got, "@") {
		t.Errorf("diagnostics %q", got)
	}
	h.shot(t, "about")
}

func TestMailTo(t *testing.T) {
	h := newHarness(t, false)
	cm := h.mailToComposer("mailto:lin@example.com?cc=ren@example.com&subject=%E5%91%A8%E6%8A%A5&body=%E4%BD%A0%E5%A5%BD")
	if cm == nil {
		t.Fatal("no composer")
	}
	if !slices.Equal(cm.to.Peek(), []string{"lin@example.com"}) || !slices.Equal(cm.cc.Peek(), []string{"ren@example.com"}) || !cm.showCc.Peek() ||
		cm.subject.Peek() != "周报" || !strings.HasPrefix(cm.doc.Text().String(), "你好") {
		t.Errorf("to %q cc %q subject %q body %q", cm.to.Peek(), cm.cc.Peek(), cm.subject.Peek(), cm.doc.Text().String())
	}
}

func TestDefaultMail(t *testing.T) {
	if !defaultMailSupported {
		t.Skip("no default email app here")
	}
	isDefault, made := false, 0
	defer func(is func() bool, make func() error) { isDefaultMail, makeDefaultMail = is, make }(isDefaultMail, makeDefaultMail)
	isDefaultMail = func() bool { return isDefault }
	makeDefaultMail = func() error { made++; isDefault = true; return nil }
	h := newHarness(t, false)
	h.checkDefaultMail()
	h.nav.Set(navSettings)
	h.settle()
	if !h.tt.HasText("默认邮件应用") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.shot(t, "default-mail")
	if err := h.tt.Click("设为默认"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if made != 1 || !h.tt.HasText("Fumi 已是默认") {
		t.Errorf("made %d, %q", made, h.tt.Texts())
	}
	h.shot(t, "default-mail-is")
}

func TestSearchServer(t *testing.T) {
	h := newHarness(t, false)
	f := h.fake()
	g, _ := h.store.Search("a", store.ParseQuery("from:github"), 1)
	msgs, _ := h.store.ThreadMessages(g[0].Thread, 0)
	f.found = []int64{msgs[0].ID}
	h.search("合同")
	h.settle()
	if h.tt.HasText("GitHub") || !h.tt.HasText("在服务器上搜索") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.tt.Click("在服务器上搜索")
	h.settle()
	if !h.tt.HasText("GitHub") || !h.tt.HasText("已包括服务器上找到的邮件") || len(f.asked) != 1 || f.asked[0] != "合同" {
		t.Errorf("%q, asked %q", h.tt.Texts(), f.asked)
	}
	h.shot(t, "search-server")
	// Another search starts with the cache's alone.
	h.search("invoice")
	h.settle()
	if h.list.src.Peek().server || !h.tt.HasText("在服务器上搜索") {
		t.Errorf("%v %q", h.list.src.Peek().server, h.tt.Texts())
	}
}

func TestFoldedSectionsStay(t *testing.T) {
	h := newHarness(t, false)
	if err := h.tt.Click("me@example.org"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.tt.HasText("Projects") {
		t.Fatalf("the section did not fold: %q", h.tt.Texts())
	}
	if !slices.Equal(h.settings.Folded, []string{"a"}) {
		t.Fatalf("folded %q", h.settings.Folded)
	}
	h.tt.Click("me@example.org")
	h.settle()
	if !h.tt.HasText("Projects") || len(h.settings.Folded) != 0 {
		t.Errorf("the section did not open again: %q, folded %q", h.tt.Texts(), h.settings.Folded)
	}
}
