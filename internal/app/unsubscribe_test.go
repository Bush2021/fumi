package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Bush2021/fumi/internal/store"
)

func TestUnsubscribeOneClick(t *testing.T) {
	var got string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.Header.Get("Content-Type") + " " + string(b)
		// A redirect is not followed.
		http.Redirect(w, r, "/thanks", http.StatusSeeOther)
	}))
	defer srv.Close()
	h := newHarness(t, false)
	h.http = srv.Client()
	h.store.AddMessages([]store.Message{{Account: "a", Mailbox: h.box("INBOX").ID, UID: 9, MessageID: "l1", Subject: "Sale",
		From: store.Address{Name: "Shop", Addr: "news@shop.example"}, Date: time.Now(), Kind: store.KindBulk,
		ListUnsubscribe: "<mailto:leave@shop.example>, <" + srv.URL + "/u/1>", OneClick: true}})
	h.settings.Categories["news@shop.example"] = "important"
	h.settle()
	h.tt.Click("Shop")
	h.settle()
	if err := h.tt.Click("退订"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Texts())
	}
	h.settle()
	if !h.tt.HasText("退订 Shop？") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.shot(t, "unsubscribe")
	h.tt.Click("确认退订")
	h.settle()
	if got != "POST application/x-www-form-urlencoded List-Unsubscribe=One-Click" {
		t.Errorf("request %q", got)
	}
	if !h.tt.HasText("已退订") || !h.unsubscribed("news@shop.example") {
		t.Errorf("%q", h.tt.Texts())
	}
}

func TestUnsubscribeByMail(t *testing.T) {
	h := newHarness(t, false)
	m := store.Message{Account: "a", From: store.Address{Addr: "news@shop.example"},
		Recipients: store.Recipients{To: []store.Address{{Addr: "me@example.org"}}}, ListUnsubscribe: "<mailto:leave@shop.example?subject=stop>"}
	u, ok := h.unsubscribeOf(m)
	if !ok || u.Mail == "" {
		t.Fatalf("%+v", u)
	}
	h.unsubscribe(m, u)
	h.settle()
	items, _ := h.outbox.List()
	if len(items) != 1 || items[0].Rcpt[0] != "leave@shop.example" || items[0].Subject != "stop" || items[0].From != "me@example.org" {
		t.Errorf("outbox %+v", items)
	}
	// The account's own mail offers none.
	if _, ok := h.unsubscribeOf(store.Message{Account: "a", From: store.Address{Addr: "me@example.org"}, ListUnsubscribe: "<https://x.com>"}); ok {
		t.Error("offered for one's own mail")
	}
}
