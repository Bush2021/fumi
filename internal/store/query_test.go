package store

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Bush2021/fumi/internal/mailmime"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]string{
		"ada":                         "ada",
		"from:ada report":             "(from:ada report)",
		"a OR b c":                    "((a | b) c)",
		"-from:bo (x OR y)":           "(-from:bo (x | y))",
		"\"two words\" see:https://x": "(two words see:https://x)",
		"https://x.com/a":             "https://x.com/a",
		"well-known":                  "well-known",
		"OR":                          "()",
		"((a":                         "a",
		"a )b":                        "(a b)",
	} {
		if got := show(Parse(in)); got != want {
			t.Errorf("Parse(%q) = %s, want %s", in, got, want)
		}
	}
}

func show(e Expr) string {
	switch e.Op {
	case OpTerm:
		if e.Key != "" {
			return e.Key + ":" + e.Value
		}
		return e.Value
	case OpNot:
		return "-" + show(e.Kids[0])
	}
	sep := " "
	if e.Op == OpOr {
		sep = " | "
	}
	out := "("
	for i, k := range e.Kids {
		if i > 0 {
			out += sep
		}
		out += show(k)
	}
	return out + ")"
}

func TestSearchSyntax(t *testing.T) {
	s := open(t)
	boxes, _ := s.SetMailboxes("a", []Mailbox{{Name: "INBOX", Role: RoleInbox}, {Name: "Trash", Role: RoleTrash}, {Name: "Projects/Fumi", Delim: "/"}})
	byName := map[string]int64{}
	for _, b := range boxes {
		byName[b.Name] = b.ID
	}
	now := time.Now()
	pdf := mailmime.Structure{Attachments: []mailmime.Part{{Name: "Q4 报告.pdf"}}}
	if err := s.AddMessages([]Message{
		{Account: "a", Mailbox: byName["INBOX"], UID: 1, MessageID: "1", Subject: "本周周报", From: Address{"Ada", "ada@x"}, Date: now.Add(-time.Hour), Size: 2 << 20, Structure: pdf, Attached: true},
		{Account: "a", Mailbox: byName["INBOX"], UID: 2, MessageID: "2", Subject: "Lunch plans", From: Address{"Bo", "bo@x"}, Date: now.AddDate(0, 0, -10), Size: 3000, Flags: Seen | Flagged},
		{Account: "a", Mailbox: byName["Projects/Fumi"], UID: 1, MessageID: "3", Subject: "Release notes", From: Address{"Cy", "cy@x"}, Date: now.AddDate(0, -2, 0), Size: 9000},
		{Account: "a", Mailbox: byName["Trash"], UID: 1, MessageID: "4", Subject: "Old lunch", From: Address{"Bo", "bo@x"}, Date: now.AddDate(-1, 0, 0)},
	}); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(pdf); len(b) == 0 {
		t.Fatal("structure")
	}
	day := now.AddDate(0, 0, -5).Format("2006-01-02")
	for q, want := range map[string]int{
		"lunch OR release":              2,
		"from:ada OR from:cy":           2,
		"-from:ada":                     2,
		"lunch -is:starred":             0,
		"(周报 OR lunch) is:unread":       1,
		"\"lunch plans\"":               1,
		"in:fumi":                       1,
		"in:inbox":                      2,
		"in:trash lunch":                0,
		"lunch":                         1,
		"filename:报告":                   1,
		"filename:pdf has:attachment":   1,
		"is:read":                       1,
		"newer_than:1w":                 1,
		"older_than:1w":                 2,
		"after:" + day:                  1,
		"before:" + day:                 2,
		"larger:1M":                     1,
		"smaller:5K":                    1,
		"newer_than:x":                  0,
		"subject:release OR subject:周报": 2,
	} {
		got, err := s.Search("a", ParseQuery(q), 10)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if len(got) != want {
			t.Errorf("%q found %d threads, want %d (%s)", q, len(got), want, show(Parse(q)))
		}
	}
}
