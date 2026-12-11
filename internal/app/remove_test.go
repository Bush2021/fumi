package app

import "testing"

func TestRemoveAccountAsks(t *testing.T) {
	h := newHarness(t, false)
	before := len(h.accounts.List)
	if before == 0 {
		t.Skip("the harness has no accounts")
	}
	h.nav.Set(navSettings)
	h.settle()
	if err := h.tt.Click("移除"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if len(h.accounts.List) != before {
		t.Fatal("removed without asking")
	}
	if err := h.tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if len(h.accounts.List) != before {
		t.Fatal("removed after Cancel")
	}
}
