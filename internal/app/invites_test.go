package app

import (
	"bytes"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-message/mail"

	"github.com/Bush2021/fumi/internal/invite"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
)

const testInvite = "BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:review-1\r\nSEQUENCE:0\r\nDTSTAMP:20261117T080000Z\r\n" +
	"ORGANIZER;CN=Mio:mailto:mio@work.example\r\nATTENDEE;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:me@example.org\r\n" +
	"SUMMARY:设计评审\r\nLOCATION:3 楼会议室\r\nDTSTART:20261120T060000Z\r\nDTEND:20261120T070000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

func TestAnswerInvite(t *testing.T) {
	h := newHarness(t, false)
	inbox := h.box("INBOX").ID
	h.settings.Categories["mio@work.example"] = "important"
	m := store.Message{Account: "a", Mailbox: inbox, UID: 20, MessageID: "inv1", Subject: "邀请：设计评审",
		From: store.Address{Name: "Mio", Addr: "mio@work.example"}, Date: time.Now(),
		Structure: mailmime.Structure{Text: &mailmime.Part{Path: []int{1}, Type: "text/plain"}, Calendar: &mailmime.Part{Path: []int{2}, Type: "text/calendar"}}}
	if err := h.store.AddMessages([]store.Message{m}); err != nil {
		t.Fatal(err)
	}
	all, _ := h.store.WithoutBodies(inbox, time.Time{}, 100)
	for _, x := range all {
		if x.MessageID == "inv1" {
			h.store.SaveBody("a", x.ID, store.Body{Text: "Mio 邀请你参加设计评审。", Calendar: testInvite}, nil, "Mio 邀请你参加设计评审。", "")
		}
	}
	h.settle()
	if err := h.tt.Click("Mio"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tt.HasText("设计评审") || !h.tt.HasText("3 楼会议室") || !h.tt.HasText("组织者 Mio · 1 位参加者") || !h.tt.HasText("接受") {
		t.Fatalf("card %q", h.tt.Texts())
	}
	h.shot(t, "invite")
	if err := h.tt.Click("接受"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if got := h.settings.Answers[h.accounts.List[0].ID+"/review-1"]; got.Status != invite.Accepted {
		t.Errorf("answer %+v", got)
	}
	h.loadOutbox()
	h.settle()
	if !h.tt.HasText("你已接受，回复还在发件箱里") {
		t.Errorf("%q", h.tt.Texts())
	}
	items, _ := h.outbox.List()
	if len(items) != 1 || items[0].Subject != "已接受：设计评审" || items[0].Rcpt[0] != "mio@work.example" {
		t.Fatalf("outbox %+v", items)
	}
	raw, _ := h.outbox.Raw(items[0].ID)
	r, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for {
		p, err := r.NextPart()
		if err != nil {
			break
		}
		typ, params, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		if typ == "text/calendar" {
			body, _ := io.ReadAll(p.Body)
			found = params["method"] == "REPLY" && strings.Contains(string(body), "PARTSTAT=ACCEPTED")
		}
	}
	if !found {
		t.Errorf("no REPLY in:\n%s", raw)
	}
}

func TestEventTime(t *testing.T) {
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.Local)
	at := func(d, h int) time.Time { return time.Date(2026, 11, d, h, 0, 0, 0, time.Local) }
	for _, c := range []struct {
		inv  invite.Invite
		want string
	}{
		{invite.Invite{Start: at(20, 14), End: at(20, 15)}, "11月20日周五 14:00 – 15:00"},
		{invite.Invite{Start: at(20, 23), End: at(21, 1)}, "11月20日周五 23:00 – 11月21日周六 01:00"},
		{invite.Invite{AllDay: true, Start: at(20, 0), End: at(21, 0)}, "11月20日周五 · 全天"},
		{invite.Invite{AllDay: true, Start: at(20, 0), End: at(23, 0)}, "11月20日周五 – 11月22日周日 · 全天"},
	} {
		if got := eventTime(&c.inv, now); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}

// An answer that did not reach the outbox can be given again, and one to
// an occurrence of a recurring event is not one to the others.
func TestAnswerNotQueued(t *testing.T) {
	h := newHarness(t, false)
	outbox := filepath.Join(filepath.Dir(h.draftsDir), "outbox")
	os.RemoveAll(outbox)
	os.WriteFile(outbox, nil, 0o600)
	acc := h.accounts.List[0]
	inv, err := invite.Parse(strings.Replace(testInvite, "SEQUENCE:0\r\n", "SEQUENCE:0\r\nRECURRENCE-ID:20261120T060000Z\r\n", 1))
	if err != nil {
		t.Fatal(err)
	}
	h.answer(store.Message{Account: "a", MessageID: "inv1"}, inv, acc, invite.Accepted)
	h.settle()
	if len(h.settings.Answers) != 0 {
		t.Errorf("answers %v", h.settings.Answers)
	}
	whole, _ := invite.Parse(testInvite)
	if answerKey(acc, inv) == answerKey(acc, whole) {
		t.Error("an occurrence is answered as the whole event")
	}
}
