package app

import (
	"os"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
)

// testLocale is the language the app shows in tests: Chinese, as the
// tests find controls by their Chinese labels.
var testLocale atomic.Value

func TestMain(m *testing.M) {
	testLocale.Store("zh-Hans")
	i18n.SetLocaleFunc(func() string { return testLocale.Load().(string) })
	os.Exit(m.Run())
}

// A toast showing says its words again in the language chosen.
func TestToastFollowsLanguage(t *testing.T) {
	h := newHarness(t, false)
	h.tt.Click("林晓, 我")
	h.settle()
	h.tt.Key(0, ui.KeyE)
	h.settle()
	if !h.tt.HasText("已归档会话") {
		t.Fatalf("no toast: %q", h.tt.Texts())
	}
	testLocale.Store("en")
	defer testLocale.Store("zh-Hans")
	// TEMP(egoist/mygo#3173): drop this reset once NewTesterWith clears
	// the language an earlier Tester set.
	defer h.tt.SetLocale("")
	h.tt.SetLocale("en")
	h.settle()
	if !h.tt.HasText("Conversation archived.") || !h.tt.HasText("Undo") {
		t.Errorf("the toast kept its language: %q", h.tt.Texts())
	}
}
