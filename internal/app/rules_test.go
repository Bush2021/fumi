package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

func TestRule(t *testing.T) {
	h := newHarness(t, false)
	var shown []mygo.NotificationOptions
	h.showNotification = func(o mygo.NotificationOptions) { shown = append(shown, o) }
	last, _ := h.store.LastMessage()
	go h.runNotifier(last)
	defer close(h.notifyKick)
	h.store.OnChange(func(store.Change) { h.kickNotifier() })

	h.search("from:golangweekly")
	h.settle()
	if err := h.tt.Click("用此搜索创建规则…"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.tt.Advance(time.Second)
	h.settle()
	if !h.tt.HasText("收件箱中有 1 封符合的邮件") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.ruleQ.read.Set(true)
	h.settle()
	h.shot(t, "rule-dialog")
	h.tt.Click("保存")
	h.settle()
	if len(h.settings.Rules) != 1 || !h.settings.Rules[0].Archive || !h.settings.Rules[0].Read || h.settings.Rules[0].Query != "from:golangweekly" {
		t.Fatalf("rules %+v", h.settings.Rules)
	}
	if ops, _ := h.store.DueOps("a", time.Now().Add(time.Hour)); len(ops) != 0 {
		t.Fatalf("the inbox's mail was changed: %+v", ops)
	}

	// New mail it finds goes to the archive, read and untold.
	inbox := h.box("INBOX").ID
	h.store.AddMessages([]store.Message{
		{Account: "a", Mailbox: inbox, UID: 40, MessageID: "gw2", Subject: "Weekly digest: Go 1.28",
			From: store.Address{Name: "Golang Weekly", Addr: "peter@golangweekly.com"}, Date: time.Now().Add(time.Second)},
	})
	h.reload()
	h.settle()
	ops, _ := h.store.DueOps("a", time.Now())
	archive := h.box("Archive").ID
	if len(ops) != 2 || !slices.ContainsFunc(ops, func(op store.Op) bool { return op.Kind == store.OpMove && op.Dest == archive }) ||
		!slices.ContainsFunc(ops, func(op store.Op) bool { return op.Kind == store.OpFlag && op.Flag == store.Seen && op.Set }) {
		t.Fatalf("ops %+v", ops)
	}
	if len(shown) != 0 {
		t.Errorf("told %+v", shown)
	}
	h.store.FinishOps("a", ops, true)

	// Settings lists it, and changes it.
	h.nav.Set(navSettings)
	h.settle()
	if !h.tt.HasText("from:golangweekly") || !h.tt.HasText("归档、标为已读") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.tt.Scroll(ui.Point{X: 800, Y: 400}, 0, 600)
	h.tt.Advance(time.Second)
	h.settle()
	h.shot(t, "rules-settings")
	// A shot in English made the page again.
	h.tt.Scroll(ui.Point{X: 800, Y: 400}, 0, 600)
	h.tt.Advance(time.Second)
	h.settle()
	// Below the rules, the page goes on: scroll back up until the row shows.
	var err error
	for range 20 {
		if err = h.tt.Click("编辑…"); err == nil {
			break
		}
		h.tt.Scroll(ui.Point{X: 800, Y: 400}, 0, -100)
		h.tt.Frame()
	}
	if err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.ruleQ.read.Set(false)
	h.ruleQ.star.Set(true)
	if err := h.tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if r := h.settings.Rules[0]; r.Read || !r.Star || len(h.settings.Rules) != 1 || !h.tt.HasText("归档、加星标") {
		t.Fatalf("rules %+v: %q", h.settings.Rules, h.tt.Texts())
	}
	h.tt.Click("删除")
	h.settle()
	if len(h.settings.Rules) != 0 || h.tt.HasText("from:golangweekly") {
		t.Errorf("rules %+v", h.settings.Rules)
	}
}

func TestRuleForSender(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("GitHub")
	h.settle()
	if err := h.tt.Click("更多操作"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem("为 GitHub 建规则…"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Menu())
	}
	h.settle()
	if !h.ruleQ.open.Peek() || !strings.HasPrefix(h.ruleQ.query.Peek(), "from:") {
		t.Errorf("query %q", h.ruleQ.query.Peek())
	}
}

func TestRuleApplyNow(t *testing.T) {
	h := newHarness(t, false)
	h.newRule("from:fastmail")
	h.ruleQ.move.Set("不移动")
	h.ruleQ.star.Set(true)
	h.ruleQ.now.Set(true)
	h.settle()
	if h.tt.HasText("加星标") == false {
		t.Fatalf("%q", h.tt.Texts())
	}
	// Fastmail's is starred already: nothing to do.
	h.tt.Click("保存")
	h.settle()
	if ops, _ := h.store.DueOps("a", time.Now().Add(time.Hour)); len(ops) != 0 {
		t.Fatalf("ops %+v", ops)
	}
	h.newRule("from:github")
	h.ruleQ.read.Set(true)
	h.ruleQ.now.Set(true)
	h.settle()
	h.tt.Click("保存")
	h.settle()
	ops, _ := h.store.DueOps("a", time.Now().Add(time.Hour))
	if len(ops) != 2 || !h.tt.HasText("已对 1 封邮件应用规则") {
		t.Fatalf("ops %+v: %q", ops, h.tt.Texts())
	}
	h.shot(t, "rule-applied")
	h.tt.Click("撤销")
	h.settle()
	if ops, _ := h.store.DueOps("a", time.Now().Add(time.Hour)); len(ops) != 0 {
		t.Errorf("ops %+v", ops)
	}
}
