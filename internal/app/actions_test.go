package app

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

func (h *harness) box(name string) store.Mailbox {
	for _, b := range h.boxes.Peek()["a"] {
		if b.Name == name {
			return b
		}
	}
	return store.Mailbox{}
}

// flags returns the flags of the messages of a mailbox, by Message-ID.
func (h *harness) flags(t *testing.T, box string) map[string]store.Flags {
	t.Helper()
	b := h.box(box)
	threads, _ := h.store.Threads(b.ID)
	targets, _ := h.store.Targets("a", b.ID, threads)
	out := map[string]store.Flags{}
	for _, tg := range targets {
		m, _, _ := h.store.Message(tg.ID)
		out[m.MessageID] = m.Flags
	}
	return out
}

func TestOpenMarksRead(t *testing.T) {
	h := newHarness(t, false)
	if h.box("INBOX").Unread != 2 {
		t.Fatalf("unread %d", h.box("INBOX").Unread)
	}
	h.tt.Click("林晓, 我")
	h.settle()
	if f := h.flags(t, "INBOX"); f["w3"]&store.Seen == 0 {
		t.Errorf("the thread opened is unread: %v", f)
	}
	if h.box("INBOX").Unread != 1 {
		t.Errorf("unread %d", h.box("INBOX").Unread)
	}
	// Marked unread, it stays so while it shows.
	h.tt.Key(ui.Shift, ui.KeyU)
	h.settle()
	if f := h.flags(t, "INBOX"); f["w3"]&store.Seen != 0 || f["w1"]&store.Seen == 0 {
		t.Errorf("unread marks the latest: %v", f)
	}
}

func TestArchiveAndUndo(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyE)
	h.settle()
	if h.tt.HasText("林晓, 我") {
		t.Fatalf("the thread archived still shows: %q", h.tt.Texts())
	}
	if !h.tt.HasText("已归档会话") || !h.tt.HasText("billing@fastmail.com") {
		t.Errorf("no toast, or the next thread did not open: %q", h.tt.Texts())
	}
	due, _ := h.store.DueOps("a", time.Now().Add(undoWindow))
	var moved []int64
	for _, op := range due {
		if op.Kind == store.OpMove && op.Dest == h.box("Archive").ID {
			moved = append(moved, op.Message)
		}
	}
	if len(moved) != 2 {
		t.Errorf("ops %+v", due)
	}
	h.shot(t, "archived")
	h.tt.Key(0, ui.KeyZ)
	h.settle()
	if !h.tt.HasText("林晓, 我") {
		t.Errorf("undo did not bring it back: %q", h.tt.Texts())
	}
	if _, ok := h.store.NextOp("a"); ok {
		due, _ := h.store.DueOps("a", time.Now().Add(time.Hour))
		for _, op := range due {
			if op.Kind != store.OpFlag {
				t.Errorf("a move left after undo: %+v", op)
			}
		}
	}
}

func TestStarAndMoveFromTheMenu(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("GitHub")
	h.settle()
	h.tt.Key(0, ui.KeyS)
	h.settle()
	if f := h.flags(t, "INBOX"); f["g1"]&store.Flagged == 0 {
		t.Errorf("not starred: %v", f)
	}
	h.tt.Key(0, ui.KeyS)
	h.settle()
	if f := h.flags(t, "INBOX"); f["g1"]&store.Flagged != 0 {
		t.Errorf("still starred: %v", f)
	}
	if err := h.tt.RightClick("GitHub"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if menu := h.tt.Menu(); !slices.Contains(menu, "归档") || !slices.Contains(menu, "移动到") {
		t.Fatalf("menu %q", menu)
	}
	if err := h.tt.ChooseMenuItem("移动到", "Projects / Fumi"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.tt.HasText("GitHub") || !h.tt.HasText("已将会话移至“Fumi”") {
		t.Errorf("%q", h.tt.Texts())
	}
}

func TestPalette(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("Golang Weekly")
	h.settle()
	h.tt.Key(ui.Cmd, ui.KeyK)
	h.settle()
	if !h.tt.HasText("写邮件") || !h.tt.HasText("归档") {
		t.Fatalf("palette %q", h.tt.Texts())
	}
	h.shot(t, "palette")
	h.tt.Type("trash")
	h.settle()
	if h.tt.HasText("转到收件箱") || !h.tt.HasText("转到已删除") {
		t.Fatalf("filtered %q", h.tt.Texts())
	}
	// The second line goes to the trash; the first deletes.
	h.tt.Key(0, ui.KeyDown)
	h.tt.Key(0, ui.KeyUp)
	h.tt.Key(0, ui.KeyEnter)
	h.settle()
	if h.tt.HasText("Golang Weekly") {
		t.Errorf("not deleted: %q", h.tt.Texts())
	}

	// In the trash, a delete is for good, and asks first. What was just
	// deleted gets there when the server moved it; this was there.
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: h.box("Trash").ID, UID: 1, MessageID: "old",
		Subject: "Old news", From: store.Address{Name: "Golang Weekly", Addr: "peter@golangweekly.com"}, Date: time.Now().Add(-time.Hour)}})
	h.settle()
	h.choose("m" + strconv.FormatInt(h.box("Trash").ID, 10))
	h.settle()
	h.tt.Click("Golang Weekly")
	h.settle()
	h.tt.Key(0, ui.KeyDelete)
	h.settle()
	if !h.tt.HasText("永久删除此会话？") {
		t.Fatalf("no question: %q", h.tt.Texts())
	}
	h.tt.Click("永久删除")
	h.settle()
	due, _ := h.store.DueOps("a", time.Now())
	if !slices.ContainsFunc(due, func(op store.Op) bool { return op.Kind == store.OpExpunge }) {
		t.Errorf("ops %+v", due)
	}
}

func TestKeys(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("GitHub")
	h.settle()
	h.tt.Key(0, ui.KeyJ)
	h.settle()
	if !h.tt.HasText("lin@example.com") {
		t.Errorf("J did not open the next thread: %q", h.tt.Texts())
	}
	h.tt.Key(0, ui.KeyK)
	h.settle()
	if !h.tt.HasText("notifications@github.com") {
		t.Errorf("K did not open the previous thread: %q", h.tt.Texts())
	}
	// Typing in the search field types.
	h.tt.Key(0, ui.KeySlash)
	h.settle()
	h.tt.Type("e")
	h.settle()
	if !h.tt.HasText("notifications@github.com") || h.tt.HasText("已归档会话") {
		t.Errorf("E archived while typing: %q", h.tt.Texts())
	}
	if h.typed.Peek() != "e" {
		t.Errorf("typed %q", h.typed.Peek())
	}
}

func TestPickSeveral(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("GitHub")
	h.settle()
	h.clickWith(ui.Cmd, "Fastmail")
	h.settle()
	if !h.tt.HasText("已选择 2 个会话") {
		t.Fatalf("%q", h.tt.Texts())
	}
	if f := h.flags(t, "INBOX"); f["n1"]&store.Seen == 0 {
		t.Fatal("seed")
	}
	h.shot(t, "picked")
	h.tt.Key(ui.Shift, ui.KeyU)
	h.settle()
	f := h.flags(t, "INBOX")
	if f["g1"]&store.Seen != 0 || f["n1"]&store.Seen != 0 {
		t.Errorf("flags %v", f)
	}
	h.tt.Key(0, ui.KeyE)
	h.settle()
	if h.tt.HasText("GitHub") || h.tt.HasText("Fastmail") || !h.tt.HasText("已归档 2 个会话") {
		t.Errorf("%q", h.tt.Texts())
	}
}

// TestCheckBoxes checks threads with their boxes, which opens none, and a
// click on a row opens it again.
func TestCheckBoxes(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("GitHub")
	h.settle()
	if err := h.tt.Click("选择 Your November invoice"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tt.HasText("已选择 1 个会话") || len(h.picked()) != 1 || h.picked()[0] == h.reader.thread.Peek() {
		t.Fatalf("one checked: %q %v", h.tt.Texts(), h.picked())
	}
	if box, _ := h.tt.AccessByRole(ui.RoleCheckBox, "选择 [Bush2021/fumi] Add the reader (#12)"); box.Checked {
		t.Error("the thread open is checked")
	}
	h.tt.Click("选择 [Bush2021/fumi] Add the reader (#12)")
	h.settle()
	if !h.tt.HasText("已选择 2 个会话") {
		t.Fatalf("two checked: %q", h.tt.Texts())
	}
	h.shot(t, "checked")
	if all, _ := h.tt.AccessByRole(ui.RoleCheckBox, "全选"); !all.Mixed {
		t.Errorf("全选 %+v", all)
	}
	h.tt.Click("全选")
	h.settle()
	if n := len(h.picked()); n != len(h.list.threads.Peek()) {
		t.Errorf("全选 checked %d of %d", n, len(h.list.threads.Peek()))
	}
	h.tt.Click("全选")
	h.settle()
	if h.list.checked() {
		t.Errorf("全选 again left %v", h.picked())
	}
	h.tt.Click("选择 Your November invoice")
	h.settle()
	h.tt.Click("GitHub")
	h.settle()
	if h.list.checked() || h.reader.thread.Peek() != h.list.threads.Peek()[0] {
		t.Errorf("a click on the row: checked %v, open %d", h.picked(), h.reader.thread.Peek())
	}
}

// moves returns the moves waiting for the engine.
func (h *harness) moves() []store.Op {
	due, _ := h.store.DueOps("a", time.Now().Add(time.Hour))
	return slices.DeleteFunc(due, func(op store.Op) bool { return op.Kind != store.OpMove })
}

func TestJunk(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("GitHub")
	h.settle()
	h.tt.Key(ui.Shift, ui.Key1)
	h.settle()
	if h.tt.HasText("GitHub") || !h.tt.HasText("已将会话标为垃圾邮件") {
		t.Fatalf("%q", h.tt.Texts())
	}
	due := h.moves()
	if len(due) != 1 || due[0].Dest != h.box("Junk").ID {
		t.Fatalf("ops %+v", due)
	}
	// Made on the server, the message is in the junk, where ! takes it back.
	h.store.FinishOps("a", due, true)
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: h.box("Junk").ID, UID: 1, MessageID: "g1",
		Subject: "[Bush2021/fumi] Add the reader (#12)", From: store.Address{Name: "GitHub", Addr: "notifications@github.com"}, Date: time.Now()}})
	h.settle()
	h.choose("m" + strconv.FormatInt(h.box("Junk").ID, 10))
	h.settle()
	h.tt.Click("GitHub")
	h.settle()
	if !h.tt.HasText("不是垃圾邮件") {
		t.Fatalf("no button: %q", h.tt.Texts())
	}
	h.tt.Key(ui.Shift, ui.Key1)
	h.settle()
	due = h.moves()
	if len(due) != 1 || due[0].Dest != h.box("INBOX").ID || !h.tt.HasText("已将会话移回收件箱") {
		t.Errorf("ops %+v, %q", due, h.tt.Texts())
	}
}

func TestMarkAllRead(t *testing.T) {
	h := newHarness(t, false)
	if err := h.tt.Click("全部标为已读"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	for id, f := range h.flags(t, "INBOX") {
		if f&store.Seen == 0 {
			t.Errorf("%s unread", id)
		}
	}
	// The sidebar's menu does a mailbox not shown.
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: h.box("Projects").ID, UID: 1, MessageID: "p1",
		Subject: "Roadmap", From: store.Address{Addr: "lin@example.com"}, Date: time.Now()}})
	h.settle()
	if err := h.tt.RightClick("Projects"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem("全部标为已读"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if f := h.flags(t, "Projects"); f["p1"]&store.Seen == 0 {
		t.Errorf("flags %v", f)
	}
}

func TestShiftCheck(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("选择 [Bush2021/fumi] Add the reader (#12)")
	h.settle()
	h.clickWith(ui.Shift, "选择 Weekly digest: Go 1.27.4 released")
	h.settle()
	if !h.tt.HasText("已选择 4 个会话") {
		t.Fatalf("%q", h.tt.Texts())
	}
}

// A row menu over several threads chosen says how many each item acts
// on, and threads a filter hides leave the choice.
func TestSeveralChosen(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("选择 [Bush2021/fumi] Add the reader (#12)")
	h.tt.Click("选择 Your November invoice")
	h.settle()
	h.tt.RightClick("GitHub")
	h.tt.Frame()
	if menu := h.tt.Menu(); !slices.Contains(menu, "归档 2 个会话") || !slices.Contains(menu, "将 2 个会话标为已读") || slices.Contains(menu, "回复") {
		t.Fatalf("menu %q", menu)
	}
	h.setFilter(store.FilterUnread)
	h.settle()
	if got := h.list.picks.PeekKeys(); len(got) != 1 || h.list.rowOf(got[0]).Subject != "[Bush2021/fumi] Add the reader (#12)" {
		t.Fatalf("picks %v", got)
	}
}

// TestRightClick acts on the row clicked without opening it.
func TestRightClick(t *testing.T) {
	h := newHarness(t, false)
	h.tt.RightClick("GitHub")
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem("加星标"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Menu())
	}
	h.settle()
	if h.reader.thread.Peek() != 0 {
		t.Error("the thread opened")
	}
	if f := h.flags(t, "INBOX"); f["g1"]&store.Seen != 0 || f["g1"]&store.Flagged == 0 {
		t.Errorf("flags %v", f)
	}
	// The toolbar says the thread is starred.
	h.tt.Click("GitHub")
	h.settle()
	if _, ok := h.tt.AccessByRole(ui.RoleButton, "取消星标"); !ok {
		t.Errorf("no 取消星标: %q", h.tt.Texts())
	}
	h.tt.RightClick("Fastmail")
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem("回复"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if cm := h.inline.Peek(); cm == nil || !slices.Contains(cm.to.Peek(), "Fastmail <billing@fastmail.com>") {
		t.Fatalf("no reply to Fastmail: %+v", h.inline.Peek())
	}
	h.tt.Type("好的")
	h.tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
}

// TestUndoClosesToast takes a move back with Z, which closes its toast.
func TestUndoClosesToast(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("GitHub")
	h.settle()
	h.tt.Key(0, ui.KeyE)
	h.settle()
	h.tt.Key(0, ui.KeyZ)
	h.settle()
	h.tt.Advance(time.Second)
	h.settle()
	if h.tt.HasText("已归档会话") {
		t.Errorf("the toast stays: %q", h.tt.Texts())
	}
}

// TestReplyStaysInTab keeps a thread replied to in its tab while it shows.
func TestReplyStaysInTab(t *testing.T) {
	h := newHarness(t, false)
	h.settings.Categories = nil
	h.reload()
	h.settle()
	h.tt.Click("通知 1")
	h.settle()
	h.tt.Click("GitHub")
	h.settle()
	thread := h.reader.thread.Peek()
	inbox := h.box("INBOX")
	sent := h.box("Sent")
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: sent.ID, UID: 9, MessageID: "g2", Subject: "Re: [Bush2021/fumi] Add the reader (#12)",
		From: store.Address{Addr: "me@example.org"}, Date: time.Now(), Flags: store.Seen, References: []string{"g1"}}})
	h.settle()
	if h.reader.thread.Peek() != thread || !h.tt.HasText("GitHub, 我") {
		t.Errorf("the thread left: %q", h.tt.Texts())
	}
	_ = inbox
}

// TestSearchClosesThread closes the thread open when a search does not
// find it, and keeps it when it does.
func TestSearchClosesThread(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("GitHub")
	h.settle()
	h.search("reader")
	h.settle()
	if h.reader.thread.Peek() == 0 || h.list.chosen.Peek() != h.reader.thread.Peek() {
		t.Fatalf("found and closed: %d %d", h.reader.thread.Peek(), h.list.chosen.Peek())
	}
	h.search("invoice")
	h.settle()
	if h.reader.thread.Peek() != 0 {
		t.Errorf("the thread stays: %q", h.tt.Texts())
	}
}

func TestMoreKeys(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("林晓, 我")
	h.settle()
	thread := h.reader.thread.Peek()
	// ; opens every message, : folds them.
	h.tt.Key(0, ui.KeySemicolon)
	h.settle()
	if !h.tt.HasText("这周完成了同步引擎和缓存，下周开始做界面。详细记录见 ") && !h.tt.HasText("大家好，") {
		t.Errorf("; left messages folded: %q", h.tt.Texts())
	}
	// U closes the thread, O opens it again.
	h.tt.Key(0, ui.KeyU)
	h.settle()
	if h.reader.thread.Peek() != 0 {
		t.Fatal("U left the thread open")
	}
	h.tt.Key(0, ui.KeyO)
	h.settle()
	if h.reader.thread.Peek() != thread {
		t.Fatal("O did not open it again")
	}
	// X checks the row chosen; * N unchecks all, * A checks all.
	h.tt.Key(0, ui.KeyX)
	h.settle()
	if !h.tt.HasText("已选择 1 个会话") {
		t.Errorf("X: %q", h.tt.Texts())
	}
	h.tt.Key(ui.Shift, ui.Key8)
	h.tt.Key(0, ui.KeyA)
	h.settle()
	if n := len(h.picked()); n != len(h.list.threads.Peek()) {
		t.Errorf("* A checked %d", n)
	}
	h.tt.Key(ui.Shift, ui.Key8)
	h.tt.Key(0, ui.KeyN)
	h.settle()
	if h.list.checked() {
		t.Error("* N left threads checked")
	}
	// [ archives and opens the newer thread.
	h.tt.Click("Fastmail")
	h.settle()
	h.tt.Key(0, ui.KeyBracketLeft)
	h.settle()
	if h.reader.thread.Peek() != thread {
		t.Errorf("[ opened %d, not the newer %d", h.reader.thread.Peek(), thread)
	}
}

func TestF5ChecksMail(t *testing.T) {
	h := newHarness(t, false)
	f := h.fake()
	h.settle()
	f.mu.Lock()
	before := f.wakes
	f.mu.Unlock()
	h.tt.Key(0, ui.KeyF5)
	h.settle()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.wakes != before+1 {
		t.Errorf("F5 woke the engine %d times", f.wakes-before)
	}
}
