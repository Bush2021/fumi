package mailmime

import (
	"strings"
	"testing"
)

func TestPrepareRemovesWhatRuns(t *testing.T) {
	src := "<html><head><style>p{color:red}</style><script>alert(1)</script></head>" +
		"<body bgcolor=\"#eee\"><p onclick=\"x()\">Hi <a href=\"javascript:x()\">a</a> <a href=\"https://e.com\">b</a></p>" +
		"<img src=\"cid:logo@x\"><img src=\"https://t.example/p.gif\"><form action=\"/x\"><input name=q>kept</form>" +
		"<iframe src=\"https://e.com\"></iframe><svg><script>x()</script></svg></body></html>"
	d := Prepare(src, Options{CIDBase: "cid/"})
	for _, bad := range []string{"alert(1)", "onclick", "javascript:", "iframe", "t.example", "<input", "x()"} {
		if strings.Contains(d.HTML, bad) {
			t.Errorf("kept %q in %s", bad, d.HTML)
		}
	}
	for _, good := range []string{"cid/logo@x", "https://e.com", "kept", "p{color:red}", "bgcolor=\"#eee\"", "default-src 'none'"} {
		if !strings.Contains(d.HTML, good) {
			t.Errorf("lost %q in %s", good, d.HTML)
		}
	}
	if d.Remote != 1 || !d.Styled {
		t.Errorf("Remote %d, Styled %v", d.Remote, d.Styled)
	}
	if d := Prepare(src, Options{Remote: true}); !strings.Contains(d.HTML, "t.example/p.gif") {
		t.Error("remote images stay out with Remote")
	}
}

func TestPrepareUnstyledTakesTheTheme(t *testing.T) {
	d := Prepare("<div>plain <b>words</b></div>", Options{Theme: Theme{Text: "#fff", Link: "#9cf", Quote: "#555"}})
	if d.Styled || !strings.Contains(d.HTML, "color:#fff") {
		t.Errorf("Styled %v: %s", d.Styled, d.HTML)
	}
}

func TestTextDecodes(t *testing.T) {
	gbk := []byte{0xd6, 0xdc, 0xb1, 0xa8} // 周报
	if got := Text(Part{Type: "text/plain", Charset: "GBK"}, gbk); got != "周报" {
		t.Errorf("GBK: %q", got)
	}
	if got := Text(Part{Type: "text/plain"}, gbk); got != "周报" {
		t.Errorf("unlabeled: %q", got)
	}
	if got := Text(Part{Type: "text/plain", Encoding: "base64", Charset: "utf-8"}, []byte("5ZGo\r\n5oql")); got != "周报" {
		t.Errorf("base64: %q", got)
	}
	if got := Text(Part{Type: "text/plain", Encoding: "quoted-printable"}, []byte("a=3Db=\r\nc")); got != "a=bc" {
		t.Errorf("qp: %q", got)
	}
	html := "<meta charset=\"gbk\"><p>" + string(gbk) + "</p>"
	if got := Text(Part{Type: "text/html"}, []byte(html)); !strings.Contains(got, "周报") {
		t.Errorf("meta charset: %q", got)
	}
}

func TestBlocks(t *testing.T) {
	b := Blocks("Hi\nthere\n> quoted\n>> deeper\nback", false)
	want := []Block{{0, "Hi\nthere"}, {1, "quoted"}, {2, "deeper"}, {0, "back"}}
	if len(b) != len(want) {
		t.Fatalf("%+v", b)
	}
	for i := range b {
		if b[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", i, b[i], want[i])
		}
	}
	f := Blocks("one two \nthree\n> a \n> b", true)
	if f[0].Text != "one two three" || f[1].Text != "a b" {
		t.Errorf("flowed: %+v", f)
	}
}

func TestSnippet(t *testing.T) {
	s := Snippet("Sounds good.\n\nOn Mon, Ada wrote:\n> earlier\n-- \nsig", 100)
	if s != "Sounds good." {
		t.Errorf("%q", s)
	}
	if got := HTMLText("<style>x{}</style><p>a</p><p>b</p>"); strings.TrimSpace(got) != "a\n\nb" && strings.Fields(got)[0] != "a" {
		t.Errorf("%q", got)
	}
}
