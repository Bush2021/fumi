package app

import (
	"strings"
	"testing"

	"github.com/Bush2021/fumi/internal/config"
)

func TestServerFields(t *testing.T) {
	s := config.Server{Host: "mail.kaede.dev", Port: 1143, Security: config.StartTLS}
	f := newServerFields(s, imapProtocol)
	if got, err := f.server(imapProtocol); err != nil || got != s {
		t.Errorf("%+v read back as %+v, %v", s, got, err)
	}
	f.port = ""
	if got, _ := f.server(imapProtocol); got.Port != 143 {
		t.Errorf("a blank STARTTLS port is %d", got.Port)
	}
	if f := newServerFields(config.Server{}, smtpProtocol); f.port != "465" || f.security != "SSL/TLS" || !f.blank() {
		t.Errorf("no SMTP server shows as %+v", f)
	}
	f.port = "99999"
	if _, err := f.server(imapProtocol); err == nil {
		t.Error("port 99999 was taken")
	}
}

func TestServerDialog(t *testing.T) {
	h := newHarness(t, false)
	h.editServers(h.accounts.List[0])
	h.settle()
	f := &h.servers
	if f.imap.host != "mail.kaede.dev" || f.imap.port != "993" || !f.smtp.blank() || f.username != "me" {
		t.Fatalf("the dialog shows %+v", *f)
	}
	h.shot(t, "servers")
	f.imap.port = "imap"
	h.tt.Click("保存")
	h.settle()
	if !f.open || f.busy || !strings.Contains(f.err, "IMAP 端口") {
		t.Errorf("a wrong port gave %+v", *f)
	}
	if h.accounts.List[0].IMAP.Port != 993 {
		t.Errorf("the account took %+v", h.accounts.List[0].IMAP)
	}
}

func TestAddAccountWithSMTP(t *testing.T) {
	h := newHarness(t, false)
	h.form.start()
	h.form.server = true
	h.settle()
	h.form.email, h.form.password = "you@kaede.dev", "pw"
	h.form.smtp.host, h.form.smtp.port = "smtp.kaede.dev", "smtp"
	h.tt.Click("添加")
	h.settle()
	if !h.form.open || h.form.busy || !strings.Contains(h.form.err, "SMTP 端口") || len(h.accounts.List) != 1 {
		t.Errorf("a wrong SMTP port gave %+v", h.form)
	}
	h.shot(t, "add-account-servers")
}
