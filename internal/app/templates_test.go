package app

import (
	"strings"
	"testing"

	"github.com/Bush2021/fumi/internal/config"
)

func TestTemplates(t *testing.T) {
	h := newHarness(t, false)
	h.fake()
	h.accounts.List[0].Signature = "<p>Kaede</p>"
	h.tt.SetSize(1280, 1100)
	h.tt.Click("林晓, 我")
	h.settle()
	h.reply(forward)
	h.settle()
	cm := h.inline
	cm.subject = "周报模板"
	cm.doc.InsertText("本周完成：")
	h.settle()
	if err := h.tt.Click("模板"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem("存为模板…"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Menu())
	}
	h.settle()
	h.shot(t, "template-save")
	if !cm.naming || cm.templateName != "周报模板" {
		t.Fatalf("naming %v %q", cm.naming, cm.templateName)
	}
	h.tt.Click("保存")
	h.settle()
	if len(h.templates.List) != 1 {
		t.Fatalf("%+v", h.templates.List)
	}
	tp := h.templates.List[0]
	if tp.Name != "周报模板" || !strings.Contains(tp.HTML, "本周完成：") || strings.Contains(tp.HTML, "Kaede") {
		t.Errorf("template %+v", tp)
	}
	if again, _ := config.LoadTemplates(h.draftsDir + "/.."); len(again.List) != 1 {
		t.Errorf("not saved: %+v", again.List)
	}

	h.discard(cm)
	h.settle()
	h.reply(replyOne)
	h.settle()
	cm = h.inline
	subject := cm.subject
	h.tt.Click("模板")
	h.tt.Frame()
	if err := h.tt.ChooseMenuItem("周报模板"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Menu())
	}
	h.settle()
	if body := cm.doc.Text().String(); !strings.HasPrefix(body, "本周完成：") || !strings.HasSuffix(body, "Kaede") || cm.subject != subject {
		t.Errorf("body %q, subject %q", body, cm.subject)
	}

	h.nav = navSettings
	h.settle()
	h.shot(t, "settings-templates")
	h.tt.Click("删除")
	h.settle()
	if len(h.templates.List) != 0 {
		t.Errorf("%+v", h.templates.List)
	}
}
