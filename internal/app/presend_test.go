package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestAttachMention(t *testing.T) {
	for text, want := range map[string]string{
		"附件是这周的周报":                          "附件",
		"I've attached the report.":         "attached",
		"Please see the enclosed invoice.":  "enclosed",
		"报告见 周报-11月.pdf，有问题再说":              "周报-11月.pdf",
		"see report.PDF and the attachment": "report.PDF",
		"详见 https://example.com/report.pdf": "",
		"下午三点开会":                            "",
		"an attachedness":                   "",
	} {
		if got := attachMention(text); got != want {
			t.Errorf("attachMention(%q) = %q, want %q", text, got, want)
		}
	}
}

// replyWith opens the first thread, starts a reply below it and types text.
func (h *harness) replyWith(text string) *composer {
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyR)
	h.settle()
	h.tt.Type(text)
	h.settle()
	return h.inline.Peek()
}

func TestSendAsksAboutAttachment(t *testing.T) {
	h := newHarness(t, false)
	h.replyWith("附件是改好的界面稿")
	h.tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
	if items, _ := h.outbox.List(); len(items) != 0 {
		t.Fatalf("sent without asking: %+v", items)
	}
	if !h.tt.HasText("没有附件") || !h.tt.HasText("邮件里写了“附件”，但没有附加文件。") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.shot(t, "check-attachment")
	h.tt.Click("仍然发送")
	h.settle()
	if items, _ := h.outbox.List(); len(items) != 1 {
		t.Fatalf("outbox %+v", items)
	}
}

// TestSendAsksAboutSubject asks about the subject first, then about the
// attachment, and sends once both are answered.
func TestSendAsksAboutSubject(t *testing.T) {
	h := newHarness(t, false)
	cm := h.replyWith("报告见 周报.pdf")
	cm.subject.Set("")
	h.tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
	if !h.tt.HasText("没有主题") || h.tt.HasText("没有附件") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.shot(t, "check-subject")
	h.tt.Click("添加主题")
	h.settle()
	if h.tt.HasText("没有主题") || !cm.subjectEl.Valid() || !cm.subjectEl.FocusWithin() {
		t.Fatalf("the subject field not focused: %q", h.tt.Texts())
	}
	h.tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
	h.tt.Click("仍然发送")
	h.settle()
	if !h.tt.HasText("没有附件") || !strings.Contains(strings.Join(h.tt.Texts(), " "), "“周报.pdf”") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.tt.Click("仍然发送")
	h.settle()
	if items, _ := h.outbox.List(); len(items) != 1 {
		t.Fatalf("outbox %+v", items)
	}
}

func TestSendAndArchive(t *testing.T) {
	h := newHarness(t, false)
	f := h.fake()
	f.hold = make(chan struct{})
	h.settings.SendArchive = true
	h.saveSettings()
	h.settle()
	h.replyWith("好的")
	if !h.tt.HasText("发送并归档") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.shot(t, "send-archive")
	thread := h.inline.Peek().thread
	h.tt.Key(ui.Cmd|ui.Shift, ui.KeyEnter)
	h.settle()
	items, _ := h.outbox.List()
	if len(items) != 1 {
		t.Fatalf("outbox %+v", items)
	}
	moves := h.moves()
	if len(moves) != 2 || moves[0].Dest != h.box("Archive").ID || moves[0].Due.Sub(items[0].Due).Abs() > time.Millisecond {
		t.Fatalf("moves %+v, due %v", moves, items[0].Due)
	}
	for _, id := range h.list.threads.Peek() {
		if id == thread {
			t.Fatal("the thread stays in the list")
		}
	}
	if !h.tt.HasText("已发送并归档") {
		t.Errorf("%q", h.tt.Texts())
	}
	h.tt.Click("撤销")
	h.settle()
	close(f.hold)
	h.settle()
	if items, _ := h.outbox.List(); len(items) != 0 {
		t.Errorf("outbox %+v", items)
	}
	if moves := h.moves(); len(moves) != 0 {
		t.Errorf("the archive stays: %+v", moves)
	}
	if cm := h.inline.Peek(); cm == nil || cm.thread != thread || h.reader.thread.Peek() != thread || h.list.chosen.Peek() != thread {
		t.Errorf("not back below its thread: reader %d, chosen %d", h.reader.thread.Peek(), h.list.chosen.Peek())
	}
}

func TestSendAndArchiveOff(t *testing.T) {
	h := newHarness(t, false)
	h.replyWith("好的")
	if h.tt.HasText("发送并归档") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.tt.Key(ui.Cmd|ui.Shift, ui.KeyEnter)
	h.settle()
	if items, _ := h.outbox.List(); len(items) != 0 {
		t.Errorf("outbox %+v", items)
	}
}
