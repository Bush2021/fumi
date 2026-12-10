package mailmime

import (
	"slices"
	"testing"
)

func TestParseUnsubscribe(t *testing.T) {
	for _, c := range []struct {
		field string
		post  bool
		want  Unsubscribe
	}{
		{"<mailto:leave@x.com?subject=stop>, <https://x.com/u?id=1>", true, Unsubscribe{Web: "https://x.com/u?id=1", Mail: "mailto:leave@x.com?subject=stop", OneClick: true}},
		{"<http://x.com/u>", true, Unsubscribe{Web: "http://x.com/u"}},
		{"<https://x.com/u>", false, Unsubscribe{Web: "https://x.com/u"}},
		{"<javascript:alert(1)>, <mailto:>", true, Unsubscribe{}},
		{"<https://x.com/very/\r\n long>", false, Unsubscribe{Web: "https://x.com/very/long"}},
	} {
		if got := ParseUnsubscribe(c.field, c.post); got != c.want {
			t.Errorf("%q: %+v, want %+v", c.field, got, c.want)
		}
	}
	if !IsOneClick(" List-Unsubscribe=One-Click ") || IsOneClick("List-Unsubscribe=Maybe") {
		t.Error("IsOneClick")
	}
	addr, subj, body, ok := MailTo("mailto:leave%2Blist@x.com?subject=stop%20it&body=bye")
	if !ok || addr != "leave+list@x.com" || subj != "stop it" || body != "bye" {
		t.Errorf("%q %q %q %v", addr, subj, body, ok)
	}
	if _, _, _, ok := MailTo("https://x.com"); ok {
		t.Error("a web address read as mail")
	}
}

func TestParseRawUnsubscribe(t *testing.T) {
	r, err := ParseRaw([]byte("From: a@x\r\nList-Unsubscribe: <https://x.com/u>\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n\r\nhi\r\n"))
	if err != nil || r.ListUnsubscribe != "<https://x.com/u>" || !r.OneClick {
		t.Errorf("%+v %v", r, err)
	}
}

func TestParseMailTo(t *testing.T) {
	l, ok := ParseMailTo("mailto:a@example.com,%20b@example.com?cc=c@example.com&BCC=d@example.com&subject=1%2B1%20%E5%91%A8%E6%8A%A5&body=line%0D%0Anext+plus")
	want := MailLink{To: []string{"a@example.com", "b@example.com"}, Cc: []string{"c@example.com"}, Bcc: []string{"d@example.com"},
		Subject: "1+1 周报", Body: "line\nnext+plus"}
	if !ok || !slices.Equal(l.To, want.To) || !slices.Equal(l.Cc, want.Cc) || !slices.Equal(l.Bcc, want.Bcc) || l.Subject != want.Subject || l.Body != want.Body {
		t.Errorf("ParseMailTo = %+v, %v; want %+v", l, ok, want)
	}
	if l, ok := ParseMailTo("mailto:?to=x@example.com"); !ok || !slices.Equal(l.To, []string{"x@example.com"}) {
		t.Errorf("to in the query: %+v, %v", l, ok)
	}
	for _, bad := range []string{"https://example.com", "mailto:a@example.com?subject=%zz"} {
		if _, ok := ParseMailTo(bad); ok {
			t.Errorf("ParseMailTo(%q) took it", bad)
		}
	}
}
