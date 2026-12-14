package app

import (
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/Bush2021/fumi/internal/config"
)

func TestServerFields(t *testing.T) {
	s := config.Server{Host: "mail.example.org", Port: 1143, Security: config.StartTLS}
	f := newServerFields(s, imapProtocol)
	if got, err := f.server(imapProtocol); err != nil || got != s {
		t.Errorf("%+v read back as %+v, %v", s, got, err)
	}
	f.port.Set("")
	if got, _ := f.server(imapProtocol); got.Port != 143 {
		t.Errorf("a blank STARTTLS port is %d", got.Port)
	}
	if f := newServerFields(config.Server{}, smtpProtocol); f.port.Peek() != "465" || f.security.Peek() != "SSL/TLS" || !f.blank() {
		t.Errorf("no SMTP server shows as %+v", f)
	}
	f.port.Set("99999")
	if _, err := f.server(imapProtocol); err == nil {
		t.Error("port 99999 was taken")
	}
}

func TestServerDialog(t *testing.T) {
	h := newHarness(t, false)
	h.editServers(h.accounts.List[0])
	h.settle()
	f := &h.servers
	if f.imap.host.Peek() != "mail.example.org" || f.imap.port.Peek() != "993" || !f.smtp.blank() || f.username.Peek() != "me" {
		t.Fatalf("the dialog shows %+v", *f)
	}
	h.shot(t, "servers")
	f.imap.port.Set("imap")
	h.tt.Click("保存")
	h.settle()
	if !f.open.Peek() || f.busy.Peek() || !strings.Contains(f.err.Peek(), "IMAP 端口") {
		t.Errorf("a wrong port gave %+v", *f)
	}
	if h.accounts.List[0].IMAP.Port != 993 {
		t.Errorf("the account took %+v", h.accounts.List[0].IMAP)
	}
}

// A check of the servers that ends after the dialog was closed and
// opened again keeps nothing and leaves the new dialog alone.
func TestServerDialogReopened(t *testing.T) {
	h := newHarness(t, false)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	f := &h.servers
	h.editServers(h.accounts.List[0])
	h.settle()
	f.imap.host.Set("127.0.0.1")
	f.imap.security.Set("none")
	f.imap.port.Set(strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
	h.tt.Click("保存")
	h.tt.Frame()
	if !f.busy.Peek() {
		t.Fatalf("the check did not start: %q", f.err.Peek())
	}
	h.tt.Click("取消")
	h.tt.Frame()
	h.editServers(h.accounts.List[0])
	h.settle()
	if !f.open.Peek() || f.err.Peek() != "" || f.imap.host.Peek() != "mail.example.org" || h.accounts.List[0].IMAP.Host != "mail.example.org" {
		t.Errorf("open %v, error %q, field %q, account %+v", f.open.Peek(), f.err.Peek(), f.imap.host.Peek(), h.accounts.List[0].IMAP)
	}
}

func TestAddAccountWithSMTP(t *testing.T) {
	h := newHarness(t, false)
	h.form.start()
	h.settle()
	if err := h.tt.Click("其他邮箱"); err != nil {
		t.Fatal(err)
	}
	h.form.server.Set(true)
	h.settle()
	h.form.email.Set("you@example.org")
	h.form.password.Set("pw")
	h.form.smtp.host.Set("smtp.example.org")
	h.form.smtp.port.Set("smtp")
	h.tt.Click("添加")
	h.settle()
	if !h.form.open.Peek() || h.form.busy.Peek() || !strings.Contains(h.form.err.Peek(), "SMTP 端口") || len(h.accounts.List) != 1 {
		t.Errorf("a wrong SMTP port gave %+v", h.form)
	}
	h.shot(t, "add-account-servers")
}

// A check of the servers canceled with the dialog adds nothing and leaves
// the dialog opened next alone when it ends.
func TestAddAccountCanceled(t *testing.T) {
	h := newHarness(t, false)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	h.form.start()
	h.settle()
	h.tt.Click("其他邮箱")
	h.form.server.Set(true)
	h.settle()
	h.form.email.Set("you@example.org")
	h.form.password.Set("pw")
	h.form.imap.host.Set("127.0.0.1")
	h.form.imap.security.Set("none")
	h.form.imap.port.Set(strconv.Itoa(addr.Port))
	h.tt.Click("添加")
	h.tt.Frame()
	if !h.form.busy.Peek() {
		t.Fatalf("the check did not start: %q", h.form.err.Peek())
	}
	h.tt.Click("取消")
	h.tt.Frame()
	h.form.start()
	h.settle()
	if h.form.busy.Peek() || h.form.err.Peek() != "" || h.form.pick.Peek() != "" || len(h.accounts.List) != 1 {
		t.Errorf("the canceled check left busy %v, error %q, step %q, %d accounts", h.form.busy.Peek(), h.form.err.Peek(), h.form.pick.Peek(), len(h.accounts.List))
	}
}
