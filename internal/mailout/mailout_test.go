package mailout

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
)

func TestBuild(t *testing.T) {
	m := Message{
		From:        &mail.Address{Name: "Aki", Address: "me@example.org"},
		To:          []*mail.Address{{Name: "林晓", Address: "lin@example.com"}},
		Bcc:         []*mail.Address{{Address: "boss@example.com"}},
		Subject:     ReplySubject("本周周报"),
		Text:        "收到。",
		HTML:        "<p>收到。</p>",
		Quote:       Quote{Intro: "林晓 wrote:", Text: "好的\n> 更早的", HTML: "<html><head><style>p{color:red}</style></head><body><p>好的</p><script>x()</script></body></html>"},
		InReplyTo:   "w3@x",
		References:  []string{"w1@x", "w3@x"},
		Attachments: []Attachment{{Name: "报告.pdf", Type: "application/pdf", Data: []byte("%PDF")}},
	}
	raw, id, err := Build(m, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(id, "@example.org") {
		t.Errorf("id %q", id)
	}
	r, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := r.Header.Subject(); s != "Re: 本周周报" {
		t.Errorf("subject %q", s)
	}
	if r.Header.Get("Bcc") != "" {
		t.Error("Bcc in the message sent")
	}
	if refs, _ := r.Header.MsgIDList("References"); len(refs) != 2 {
		t.Errorf("references %v", refs)
	}
	var text, html, att string
	for {
		p, err := r.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(p.Body)
		switch h := p.Header.(type) {
		case *mail.InlineHeader:
			ct, _, _ := h.ContentType()
			if ct == "text/plain" {
				text = string(b)
			} else {
				html = string(b)
			}
		case *mail.AttachmentHeader:
			att, _ = h.Filename()
		}
	}
	if text = strings.ReplaceAll(text, "\r\n", "\n"); !strings.Contains(text, "收到。\n\n林晓 wrote:\n> 好的\n>> 更早的") {
		t.Errorf("text %q", text)
	}
	if !strings.Contains(html, "<blockquote") || !strings.Contains(html, "<p>好的</p>") || strings.Contains(html, "x()") || !strings.Contains(html, "color:red") {
		t.Errorf("html %q", html)
	}
	if att != "报告.pdf" {
		t.Errorf("attachment %q", att)
	}
	withBcc, _, _ := Build(m, true)
	if !bytes.Contains(withBcc, []byte("boss@example.com")) {
		t.Error("no Bcc in the copy kept")
	}
	if got := m.Recipients(); len(got) != 2 {
		t.Errorf("recipients %v", got)
	}
}

type backend struct{ got chan []string }

func (b backend) NewSession(*smtp.Conn) (smtp.Session, error) { return &session{b: b}, nil }

type session struct {
	b    backend
	user bool
	rcpt []string
}

func (s *session) AuthMechanisms() []string { return []string{sasl.Plain} }
func (s *session) Auth(string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(_, user, pass string) error {
		if user != "me" || pass != "pw" {
			return &smtp.SMTPError{Code: 535, Message: "authentication failed"}
		}
		s.user = true
		return nil
	}), nil
}
func (s *session) Mail(string, *smtp.MailOptions) error { return nil }
func (s *session) Rcpt(to string, _ *smtp.RcptOptions) error {
	if strings.HasPrefix(to, "nobody@") {
		return &smtp.SMTPError{Code: 550, Message: "no such user"}
	}
	s.rcpt = append(s.rcpt, to)
	return nil
}
func (s *session) Data(r io.Reader) error {
	if !s.user {
		return &smtp.SMTPError{Code: 530, Message: "sign in first"}
	}
	io.Copy(io.Discard, r)
	s.b.got <- s.rcpt
	return nil
}
func (s *session) Reset()        {}
func (s *session) Logout() error { return nil }

func TestSend(t *testing.T) {
	be := backend{got: make(chan []string, 1)}
	srv := smtp.NewServer(be)
	srv.AllowInsecureAuth = true
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	defer srv.Close()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	p, _ := strconv.Atoi(port)
	s := config.Server{Host: host, Port: p, Security: config.Plain}
	ctx := context.Background()
	if err := Test(ctx, s, "me", "wrong"); !errors.Is(err, ErrAuth) || !Permanent(err) {
		t.Errorf("wrong password: %v", err)
	}
	if err := Send(ctx, s, "me", "pw", "me@x", []string{"a@x", "b@x"}, []byte("Subject: hi\r\n\r\nhi\r\n")); err != nil {
		t.Fatal(err)
	}
	if got := <-be.got; len(got) != 2 {
		t.Errorf("rcpt %v", got)
	}
	err = Send(ctx, s, "me", "pw", "me@x", []string{"nobody@x"}, []byte("Subject: hi\r\n\r\nhi\r\n"))
	if !Permanent(err) {
		t.Errorf("refused recipient: %v", err)
	}
}

func TestOutbox(t *testing.T) {
	o, err := OpenOutbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	it, err := o.Add(Item{Account: "a", Subject: "hi"}, []byte("raw"), []byte("copy"), 0)
	if err != nil {
		t.Fatal(err)
	}
	it.Sent = true
	o.Save(it)
	items, _ := o.List()
	if len(items) != 1 || !items[0].Sent {
		t.Fatalf("items %+v", items)
	}
	if c, _ := o.Copy(it.ID); string(c) != "copy" {
		t.Errorf("copy %q", c)
	}
	o.Remove(it.ID)
	if items, _ := o.List(); len(items) != 0 {
		t.Errorf("items %+v", items)
	}
}

func TestBuildCalendarReply(t *testing.T) {
	m := Message{From: &mail.Address{Name: "Aki", Address: "me@example.org"}, To: []*mail.Address{{Address: "mio@work.example"}},
		Subject: "已接受：设计评审", Text: "Aki 已接受。", Calendar: "BEGIN:VCALENDAR\r\nMETHOD:REPLY\r\nEND:VCALENDAR\r\n", CalendarMethod: "REPLY"}
	raw, _, err := Build(m, false)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, "multipart/alternative") || !regexp.MustCompile(`(?i)Content-Type: text/calendar;[^\r\n]*method=REPLY`).MatchString(s) {
		t.Errorf("no calendar alternative:\n%s", s)
	}
}

func TestBuildInline(t *testing.T) {
	m := Message{
		From:        &mail.Address{Address: "me@example.org"},
		To:          []*mail.Address{{Address: "lin@example.com"}},
		Subject:     "截图",
		Text:        "看图：\nshot.png",
		HTML:        `<p>看图：</p><p><img src="cid:img1@example.org" alt="shot.png"></p>`,
		Inline:      []Inline{{ContentID: "img1@example.org", Name: "截图.png", Type: "image/png", Data: []byte("\x89PNG")}},
		Attachments: []Attachment{{Name: "a.txt", Type: "text/plain", Data: []byte("a")}},
	}
	raw, _, err := Build(m, false)
	if err != nil {
		t.Fatal(err)
	}
	r, err := mailmime.ParseRaw(raw)
	if err != nil {
		t.Fatal(err)
	}
	s := r.Structure
	if s.Text == nil || s.HTML == nil || len(s.Related) != 1 || len(s.Attachments) != 1 {
		t.Fatalf("structure %+v", s)
	}
	if p := s.Related[0]; p.ContentID != "img1@example.org" || p.Type != "image/png" || p.Name != "截图.png" {
		t.Errorf("inline %+v", p)
	}
	if !bytes.Contains(raw, []byte("multipart/related")) {
		t.Errorf("no multipart/related:\n%s", raw)
	}
}

// A server that took the message and closed before answering QUIT has
// sent it: the outbox must not send it again.
func TestSendQuitUnanswered(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		io.WriteString(c, "220 x\r\n")
		data := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if data {
				if line == ".\r\n" {
					data = false
					io.WriteString(c, "250 queued\r\n")
				}
				continue
			}
			switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
			case strings.HasPrefix(cmd, "DATA"):
				data = true
				io.WriteString(c, "354 go on\r\n")
			case cmd == "QUIT":
				return
			default:
				io.WriteString(c, "250 ok\r\n")
			}
		}
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	p, _ := strconv.Atoi(port)
	s := config.Server{Host: host, Port: p, Security: config.Plain}
	if err := Send(context.Background(), s, "me", "pw", "me@x", []string{"a@x"}, []byte("Subject: hi\r\n\r\nhi\r\n")); err != nil {
		t.Errorf("a message the server took failed: %v", err)
	}
}

func TestOutboxCancel(t *testing.T) {
	o, err := OpenOutbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, _ := o.Add(Item{Subject: "a"}, []byte("raw"), []byte("copy"), 0)
	b, _ := o.Add(Item{Subject: "b"}, []byte("raw"), []byte("copy"), 0)
	if !o.Claim(b.ID) {
		t.Fatal("no claim")
	}
	if _, ok, err := o.Cancel(b.ID); ok || err != nil {
		t.Errorf("an item being sent was taken back: %v", err)
	}
	o.Release(b.ID)
	if it, ok, err := o.Cancel(a.ID); !ok || err != nil || it.Subject != "a" {
		t.Errorf("cancel %+v %v %v", it, ok, err)
	}
	if o.Claim(a.ID) {
		t.Error("an item taken back was claimed")
	}
	if items, _ := o.List(); len(items) != 1 || items[0].ID != b.ID {
		t.Errorf("items %+v", items)
	}
}
