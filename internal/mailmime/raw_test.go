package mailmime

import (
	"slices"
	"strings"
	"testing"
)

const rawMail = "From: a@x\r\nSubject: t\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=M\r\n\r\n" +
	"--M\r\nContent-Type: multipart/alternative; boundary=A\r\n\r\n" +
	"--A\r\nContent-Type: text/plain; charset=gbk\r\nContent-Transfer-Encoding: base64\r\n\r\nxOO6ww==\r\n" +
	"--A\r\nContent-Type: multipart/related; boundary=R\r\n\r\n" +
	"--R\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n<p>=E4=BD=A0=E5=A5=BD</p><img src=3D\"cid:logo\">\r\n" +
	"--R\r\nContent-Type: image/png\r\nContent-ID: <logo>\r\nContent-Transfer-Encoding: base64\r\n\r\niVBORw==\r\n--R--\r\n" +
	"--A\r\nContent-Type: text/calendar; charset=utf-8; method=REQUEST\r\n\r\nBEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n--A--\r\n" +
	"--M\r\nContent-Type: application/pdf; name=\"=?UTF-8?B?5Y+R56Wo?=.pdf\"\r\nContent-Disposition: attachment\r\nContent-Transfer-Encoding: base64\r\n\r\nJVBERg==\r\n--M--\r\n"

func TestParseRaw(t *testing.T) {
	r, err := ParseRaw([]byte(rawMail))
	if err != nil {
		t.Fatal(err)
	}
	s := r.Structure
	if s.Text == nil || !slices.Equal(s.Text.Path, []int{1, 1}) || r.Text(*s.Text) != "你好" {
		t.Errorf("text %+v %q", s.Text, r.Text(*s.Text))
	}
	if s.HTML == nil || !slices.Equal(s.HTML.Path, []int{1, 2, 1}) || !strings.Contains(r.Text(*s.HTML), "<p>你好</p>") {
		t.Errorf("html %+v", s.HTML)
	}
	if len(s.Related) != 1 || s.Related[0].ContentID != "logo" || string(r.Content(s.Related[0])) != "\x89PNG" {
		t.Errorf("related %+v", s.Related)
	}
	if s.Calendar == nil || !strings.HasPrefix(r.Text(*s.Calendar), "BEGIN:VCALENDAR") {
		t.Errorf("calendar %+v", s.Calendar)
	}
	if len(s.Attachments) != 1 || s.Attachments[0].Name != "发票.pdf" || !slices.Equal(s.Attachments[0].Path, []int{2}) || string(r.Content(s.Attachments[0])) != "%PDF" {
		t.Errorf("attachments %+v", s.Attachments)
	}
}
