package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/emersion/go-ical"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/internal/webcal"
)

const password = "hunter2-not-for-the-output"

// day0 is the day the fixture's mail is about, noon in UTC so that it is
// the same date in every time zone the tests may run in.
var day0 = time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)

type fixture struct {
	dir, cache         string
	imap, gmail, graph config.Account
}

// newFixture makes a profile as Fumi leaves it: three accounts, their
// mail in the cache, two calendars of the Gmail account, one of them
// hidden, three calendars subscribed to, and a password.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{dir: t.TempDir()}
	f.cache = filepath.Join(f.dir, "cache")
	accs, err := config.Load(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	f.imap = accs.Add(config.Account{Name: "Robin Vale", Email: "robin@vale.example", Username: "robin",
		IMAP: config.Server{Host: "mail.vale.example", Port: 993, Security: config.TLS}})
	f.gmail = accs.Add(config.Account{Kind: config.KindGmail, Name: "Robin Vale", Email: "robin.vale@gmail.example",
		Aliases: []config.Identity{{Name: "Robin Vale", Email: "rv@alias.example"}}})
	f.graph = accs.Add(config.Account{Kind: config.KindGraph, Email: "robin@outlook.example"})
	if err := accs.Save(); err != nil {
		t.Fatal(err)
	}
	secrets, err := json.Marshal(map[string]string{f.imap.SecretKey(): password})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "secrets.json"), secrets, 0o600); err != nil {
		t.Fatal(err)
	}
	settings, err := config.LoadSettings(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	// Three calendars subscribed to: one read, one hidden, one not read
	// yet.
	settings.Subscriptions = []config.Subscription{{ID: "lessons", Color: "#3366cc"},
		{ID: "team", Name: "Team", Color: "#cc3366"}, {ID: "pending", Name: "Pending", Color: "#33cc66"}}
	settings.HiddenCalendars = []string{hiddenKey(f.gmail.ID, "/holidays/"), "team"}
	if err := settings.Save(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.cache, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(f.cache, "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	box := func(account string, list ...store.Mailbox) map[string]int64 {
		got, err := st.SetMailboxes(account, list)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]int64{}
		for _, b := range got {
			m[b.Name] = b.ID
		}
		return m
	}
	ib := box(f.imap.ID, store.Mailbox{Name: "INBOX", Role: store.RoleInbox}, store.Mailbox{Name: "Sent", Role: store.RoleSent},
		store.Mailbox{Name: "Trash", Role: store.RoleTrash}, store.Mailbox{Name: "Projects", Delim: "/", NoSelect: true},
		store.Mailbox{Name: "Projects/Garden", Delim: "/"})
	gb := box(f.gmail.ID, store.Mailbox{Name: "INBOX", Role: store.RoleInbox}, store.Mailbox{Name: "[Gmail]/All Mail", Delim: "/", Role: store.RoleAll})
	ob := box(f.graph.ID, store.Mailbox{Name: "Inbox", Role: store.RoleInbox})
	me := store.Address{Name: "Robin Vale", Addr: "robin@vale.example"}
	ada := store.Address{Name: "Ada", Addr: "ada@friends.example"}
	pdf := mailmime.Structure{Text: &mailmime.Part{Path: []int{1}, Type: "text/html"},
		Attachments: []mailmime.Part{{Path: []int{2}, Type: "application/pdf", Name: "invoice-42.pdf", Size: 18000}}}
	msgs := []store.Message{
		{Account: f.imap.ID, Mailbox: ib["INBOX"], UID: 1, MessageID: "lunch@friends", Date: day0, Subject: "Lunch on Friday?",
			From: ada, Recipients: store.Recipients{To: []store.Address{me}}},
		{Account: f.imap.ID, Mailbox: ib["Sent"], UID: 1, MessageID: "re-lunch@vale", InReplyTo: "lunch@friends", References: []string{"lunch@friends"},
			Date: day0.Add(time.Hour), Subject: "Re: Lunch on Friday?", From: me, Recipients: store.Recipients{To: []store.Address{ada}},
			Flags: store.Seen | store.Answered, Snippet: "Yes, noon works"},
		{Account: f.imap.ID, Mailbox: ib["INBOX"], UID: 2, MessageID: "invoice@shop", Date: day0.Add(48 * time.Hour), Subject: "Invoice 42",
			From: store.Address{Name: "Shop", Addr: "billing@shop.example"}, Flags: store.Seen | store.Flagged, Structure: pdf, Attached: true},
		{Account: f.imap.ID, Mailbox: ib["INBOX"], UID: 3, MessageID: "review@work", Date: day0.Add(72 * time.Hour), Subject: "Invitation: Design review",
			From: store.Address{Name: "Bo", Addr: "bo@work.example"}},
		{Account: f.imap.ID, Mailbox: ib["Trash"], UID: 1, MessageID: "old@news", Date: day0.AddDate(0, 0, -10), Subject: "Old newsletter",
			From: store.Address{Addr: "news@letters.example"}},
		{Account: f.imap.ID, Mailbox: ib["Projects/Garden"], UID: 1, MessageID: "build@ci", Date: day0.Add(-24 * time.Hour), Subject: "Build passed",
			From: store.Address{Addr: "ci@builds.example"}, Flags: store.Seen},
		{Account: f.gmail.ID, Mailbox: gb["INBOX"], Remote: "g1", MessageID: "order@store", Date: day0.Add(24 * time.Hour), Subject: "Your order shipped",
			From: store.Address{Name: "Store", Addr: "orders@store.example"}},
		{Account: f.gmail.ID, Mailbox: gb["[Gmail]/All Mail"], Remote: "g1", MessageID: "order@store", Date: day0.Add(24 * time.Hour), Subject: "Your order shipped",
			From: store.Address{Name: "Store", Addr: "orders@store.example"}},
		{Account: f.graph.ID, Mailbox: ob["Inbox"], Remote: "o1", MessageID: "sync@corp", Date: day0.Add(96 * time.Hour), Subject: "周会纪要",
			From: store.Address{Name: "Lin", Addr: "lin@corp.example"}, Snippet: "本周的会议纪要"},
	}
	if err := st.AddMessages(msgs); err != nil {
		t.Fatal(err)
	}
	bodies := map[string]store.Body{
		"lunch@friends": {Text: "Shall we meet at noon?\r\n\r\n\r\n\r\nAda"},
		"invoice@shop": {HTML: "<html><head><style>p{}</style></head><body><p>Total:</p><p>42 EUR</p>" +
			"<div class=\"gmail_quote\">On Mon, Shop wrote:<blockquote>Invoice 41 was paid.</blockquote></div></body></html>"},
		"review@work": {Text: "Join us.", Calendar: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:test\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\n" +
			"UID:review\r\nDTSTAMP:20261101T000000Z\r\nSUMMARY:Design review\r\nDTSTART:20261110T150000Z\r\nDTEND:20261110T160000Z\r\n" +
			"LOCATION:Room 4\r\nORGANIZER;CN=Bo:mailto:bo@work.example\r\nATTENDEE;CN=Robin Vale;PARTSTAT=NEEDS-ACTION:mailto:robin@vale.example\r\n" +
			"END:VEVENT\r\nEND:VCALENDAR\r\n"},
		"order@store": {Text: "Your parcel is on its way.\r\n\r\nOn Tue, Robin Vale wrote:\r\n> Where is order 7?\r\n>> Ordered on Monday"},
	}
	for _, b := range []int64{ib["INBOX"], gb["INBOX"], gb["[Gmail]/All Mail"]} {
		got, err := st.WithoutBodies(b, time.Time{}, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range got {
			if body, ok := bodies[m.MessageID]; ok {
				words := body.Text + " " + mailmime.HTMLText(body.HTML)
				if err := st.SaveBody(m.Account, m.ID, body, nil, mailmime.Snippet(words, 100), words); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	// The calendars, as caldav.Engine keeps them.
	type object struct {
		ETag string
		Data *ical.Calendar
	}
	type stored struct {
		Path, Name, Color string
		ReadOnly          bool
		Token             string
		Objects           map[string]object
	}
	objects := func(events map[string]string) map[string]object {
		m := map[string]object{}
		for path, ev := range events {
			cal, err := ical.NewDecoder(strings.NewReader("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:test\r\nBEGIN:VEVENT\r\nDTSTAMP:20261101T000000Z\r\n" +
				ev + "END:VEVENT\r\nEND:VCALENDAR\r\n")).Decode()
			if err != nil {
				t.Fatal(err)
			}
			m[path] = object{"e", cal}
		}
		return m
	}
	b, err := json.Marshal(struct{ Calendars []stored }{[]stored{
		{Path: "/personal/", Name: "Personal", Token: "sync-token-1", Objects: objects(map[string]string{
			"/personal/dentist.ics": "UID:dentist\r\nSUMMARY:Dentist\r\nLOCATION:Main St 1\r\nDESCRIPTION:Bring the card\r\nDTSTART:20261104T140000Z\r\nDTEND:20261104T150000Z\r\n",
			"/personal/gym.ics":     "UID:gym\r\nSUMMARY:Gym\r\nDTSTART:20261027T120000Z\r\nDTEND:20261027T130000Z\r\nRRULE:FREQ=WEEKLY;COUNT=10\r\n",
			"/personal/trip.ics":    "UID:trip\r\nSUMMARY:Trip\r\nDTSTART;VALUE=DATE:20261106\r\nDTEND;VALUE=DATE:20261108\r\n",
			"/personal/later.ics":   "UID:later\r\nSUMMARY:Later\r\nDTSTART:20261201T120000Z\r\nDTEND:20261201T130000Z\r\n",
		})},
		{Path: "/holidays/", Name: "Holidays", ReadOnly: true, Objects: objects(map[string]string{
			"/holidays/feast.ics": "UID:feast\r\nSUMMARY:Feast day\r\nDTSTART;VALUE=DATE:20261105\r\nDTEND;VALUE=DATE:20261106\r\n",
		})},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.cache, "calendars"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.cache, "calendars", f.gmail.ID+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct{ id, name, event string }{
		{"lessons", "Lessons", "UID:reading\r\nSUMMARY:Reading group\r\nDTSTART:20261105T170000Z\r\nDTEND:20261105T180000Z\r\n"},
		{"team", "Team feed", "UID:standup\r\nSUMMARY:Standup\r\nDTSTART:20261105T150000Z\r\nDTEND:20261105T151500Z\r\n"},
	} {
		snap := webcal.Snapshot{Name: s.name, Data: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:test\r\nBEGIN:VEVENT\r\nDTSTAMP:20261101T000000Z\r\n" +
			s.event + "END:VEVENT\r\nEND:VCALENDAR\r\n"}
		if err := snap.Save(filepath.Join(f.cache, "calendars", "subscription-"+s.id+".json")); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// run runs a command on the fixture's profile.
func (f *fixture) run(t *testing.T, args ...string) (out, errs string, code int) {
	t.Helper()
	var o, e bytes.Buffer
	code = Run(args, f.dir, &o, &e)
	if strings.Contains(o.String()+e.String(), password) {
		t.Errorf("%q told the password", args)
	}
	return o.String(), e.String(), code
}

// runJSON runs a command with -json, returning its answer as T, or what it
// wrote to stderr when it failed.
func runJSON[T any](t *testing.T, f *fixture, args ...string) (T, string) {
	t.Helper()
	var v T
	out, errs, code := f.run(t, append(args, "-json")...)
	if code != 0 {
		return v, errs
	}
	if strings.Count(out, "\n") != 1 {
		t.Errorf("%q: not one line of JSON: %s", args, out)
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("%q: %v: %s", args, err, out)
	}
	return v, ""
}

func TestAccounts(t *testing.T) {
	f := newFixture(t)
	out, msg := runJSON[accountsOut](t, f, "accounts")
	if msg != "" || len(out.Accounts) != 3 {
		t.Fatalf("%+v %s", out, msg)
	}
	imap, gmail, graph := out.Accounts[0], out.Accounts[1], out.Accounts[2]
	var folders []string
	for _, b := range imap.Folders {
		folders = append(folders, b.Name)
	}
	if imap.Kind != "imap" || imap.Email != "robin@vale.example" || !slices.Equal(folders, []string{"INBOX", "Projects/Garden", "Sent", "Trash"}) ||
		imap.Folders[0].Unread != 2 || imap.Folders[0].Role != "inbox" || imap.Calendars != nil || imap.Note != "none synced" {
		t.Errorf("IMAP account %+v", imap)
	}
	if gmail.Kind != "gmail" || !slices.Equal(gmail.Aliases, []string{"rv@alias.example"}) ||
		!slices.Equal(gmail.Calendars, []calendarOut{{"Personal", false}, {"Holidays", true}}) {
		t.Errorf("Gmail account %+v", gmail)
	}
	if graph.Kind != "microsoft" || !strings.Contains(graph.Note, "Microsoft") {
		t.Errorf("Microsoft account %+v", graph)
	}
	if want := []subscriptionOut{{"Lessons", false, ""}, {"Team", true, ""}, {"Pending", false, "not read yet"}}; !slices.Equal(out.Subscriptions, want) {
		t.Errorf("subscriptions %+v", out.Subscriptions)
	}

	text, errs, code := f.run(t, "accounts")
	want := `robin@vale.example (IMAP)
  folders:
    INBOX (inbox, 2 unread)
    Projects/Garden
    Sent (sent)
    Trash (trash, 1 unread)
  calendars: none synced
robin.vale@gmail.example (Gmail)
  also sends as rv@alias.example
  folders:
    INBOX (inbox, 1 unread)
    [Gmail]/All Mail (all, 1 unread)
  calendars:
    Personal
    Holidays (hidden in Fumi)
robin@outlook.example (Microsoft)
  folders:
    Inbox (inbox, 1 unread)
  calendars: Fumi does not sync the calendars of Microsoft accounts
calendars subscribed to:
  Lessons
  Team (hidden in Fumi)
  Pending (not read yet)
`
	if text != want || errs != "" || code != 0 {
		t.Errorf("accounts: %d %s\n%s", code, errs, text)
	}
	if _, errs, code := f.run(t, "accounts", "extra"); code != exitUsage || errs == "" {
		t.Errorf("an argument: %d %q", code, errs)
	}
}

func subjects(out threadsOut) []string {
	var s []string
	for _, t := range out.Threads {
		s = append(s, t.Subject)
	}
	return s
}

func TestSearch(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct {
		args []string
		want []string
	}{
		{nil, []string{"周会纪要", "Invitation: Design review", "Invoice 42", "Your order shipped", "Lunch on Friday?"}},
		{[]string{"lunch"}, []string{"Lunch on Friday?"}},
		{[]string{"eur"}, []string{"Invoice 42"}},
		{[]string{"is:starred", "has:attachment"}, []string{"Invoice 42"}},
		{[]string{"is:starred has:attachment"}, []string{"Invoice 42"}},
		{[]string{"会议"}, []string{"周会纪要"}},
		{[]string{"subject:\"design review\""}, []string{"Invitation: Design review"}},
		{[]string{"newsletter"}, nil},
		{[]string{"-folder", "trash"}, []string{"Old newsletter"}},
		{[]string{"-folder", "Garden"}, []string{"Build passed"}},
		{[]string{"-folder", "inbox", "-account", "rv@alias.example"}, []string{"Your order shipped"}},
		{[]string{"-account", f.graph.ID}, []string{"周会纪要"}},
		{[]string{"-since", "2026-11-03", "-until", "2026-11-04"}, []string{"Invoice 42", "Your order shipped"}},
		{[]string{"-limit", "2"}, []string{"周会纪要", "Invitation: Design review"}},
		// Flags after the query, as assistants write them.
		{[]string{"from:ada", "-limit", "1"}, []string{"Lunch on Friday?"}},
	} {
		out, msg := runJSON[threadsOut](t, f, append([]string{"search"}, c.args...)...)
		if msg != "" || !slices.Equal(subjects(out), c.want) {
			t.Errorf("%q: %q %s", c.args, subjects(out), msg)
		}
		if more := slices.Equal(c.args, []string{"-limit", "2"}); more != out.More {
			t.Errorf("%q: more %v", c.args, out.More)
		}
	}

	out, _ := runJSON[threadsOut](t, f, "search", "from:ada")
	if len(out.Threads) != 1 {
		t.Fatalf("%+v", out)
	}
	lunch := out.Threads[0]
	if lunch.Messages != 2 || !slices.Equal(lunch.Participants, []string{"Ada", "me"}) || lunch.From != "Ada <ada@friends.example>" ||
		lunch.Account != "robin@vale.example" || !lunch.Unread || lunch.Date != stamp(day0) {
		t.Errorf("thread %+v", lunch)
	}

	text, errs, code := f.run(t, "search", "-folder", "inbox", "-account", "robin@vale.example")
	ids, _ := runJSON[threadsOut](t, f, "search", "-folder", "inbox", "-account", "robin@vale.example")
	var want strings.Builder
	for _, th := range ids.Threads {
		if th.Subject == "Lunch on Friday?" {
			want.WriteString(fmt.Sprintf("%d  %s  Ada, me (2)  Lunch on Friday? (unread)\n", th.Thread, clock(day0)))
			want.WriteString(fmt.Sprintf("%*s  Yes, noon works\n", len(fmt.Sprint(th.Thread)), ""))
		}
	}
	if !strings.Contains(text, want.String()) || strings.Contains(text, "robin@vale.example") || errs != "" || code != 0 {
		t.Errorf("search: %d %s\n%s\nwant in it:\n%s", code, errs, text, want.String())
	}
	if text, _, _ := f.run(t, "search"); !strings.Contains(text, "  robin@outlook.example  Lin  周会纪要 (unread)\n") {
		t.Errorf("several accounts:\n%s", text)
	}
	if _, errs, _ := f.run(t, "search", "-limit", "1"); !strings.Contains(errs, "more threads match") {
		t.Errorf("more: %q", errs)
	}
	if text, errs, code := f.run(t, "search", "newsletter"); text != "" || !strings.Contains(errs, "no threads") || code != 0 {
		t.Errorf("none: %d %q %q", code, text, errs)
	}

	for name, args := range map[string][]string{
		"no account": {"-account", "who@where.example"},
		"no folder":  {"-folder", "Receipts"},
		"bad date":   {"-since", "yesterday"},
		"bad limit":  {"-limit", "0"},
		"bad flag":   {"-colour"},
	} {
		if _, errs, code := f.run(t, append([]string{"search"}, args...)...); code != exitUsage || errs == "" {
			t.Errorf("%s: %d %q", name, code, errs)
		}
	}
}

func thread(t *testing.T, f *fixture, query string) string {
	t.Helper()
	out, msg := runJSON[threadsOut](t, f, "search", query)
	if msg != "" || len(out.Threads) != 1 {
		t.Fatalf("%s: %+v %s", query, out, msg)
	}
	return fmt.Sprint(out.Threads[0].Thread)
}

func TestShow(t *testing.T) {
	f := newFixture(t)
	lunch := thread(t, f, "lunch")
	out, msg := runJSON[messagesOut](t, f, "show", lunch)
	if msg != "" || len(out.Messages) != 2 || out.Subject != "Lunch on Friday?" || out.Account != "robin@vale.example" {
		t.Fatalf("%+v %s", out, msg)
	}
	first, reply := out.Messages[0], out.Messages[1]
	if !first.Downloaded || first.Body != "Shall we meet at noon?\n\nAda" || first.Folder != "INBOX" || !first.Unread ||
		!slices.Equal(first.To, []string{"Robin Vale <robin@vale.example>"}) {
		t.Errorf("first %+v", first)
	}
	if reply.Downloaded || reply.Body != "" || reply.Snippet != "Yes, noon works" || reply.Folder != "Sent" || !reply.Answered {
		t.Errorf("reply %+v", reply)
	}
	text, errs, code := f.run(t, "show", lunch)
	want := "thread " + lunch + " in robin@vale.example, 2 messages\n\n--- 1/2 ---\n" +
		"From: Ada <ada@friends.example>\nTo: Robin Vale <robin@vale.example>\nSubject: Lunch on Friday?\n" +
		"Date: " + day0.Local().Format("Mon 2006-01-02 15:04") + "\nFolder: INBOX\nFlags: unread\n\nShall we meet at noon?\n\nAda\n\n--- 2/2 ---\n" +
		"From: Robin Vale <robin@vale.example>\nTo: Ada <ada@friends.example>\nSubject: Re: Lunch on Friday?\n" +
		"Date: " + day0.Add(time.Hour).Local().Format("Mon 2006-01-02 15:04") + "\nFolder: Sent\nFlags: answered\n\n" +
		"(body not downloaded; opening the message in Fumi downloads it)\nYes, noon works\n"
	if text != want || errs != "" || code != 0 {
		t.Errorf("show: %d %s\n%s\nwant:\n%s", code, errs, text, want)
	}

	out, _ = runJSON[messagesOut](t, f, "show", thread(t, f, "invoice"))
	inv := out.Messages[0]
	if inv.Body != "Total:\n42 EUR" || len(inv.Attachments) != 1 || inv.Attachments[0].Name != "invoice-42.pdf" || !inv.Starred {
		t.Errorf("invoice %+v", inv)
	}
	if text, _, _ := f.run(t, "show", thread(t, f, "invoice")); !strings.Contains(text, "Attachment: invoice-42.pdf (application/pdf, 18 KB)\n") ||
		!strings.Contains(text, "\nTotal:\n42 EUR\n[quoted text hidden; -quoted shows it]\n") {
		t.Errorf("invoice:\n%s", text)
	}
	// The quotation a reply ends with shows with -quoted alone, as in
	// Fumi's reader.
	if first.QuoteHidden || !inv.QuoteHidden || strings.Contains(inv.Body, "Invoice 41") {
		t.Errorf("hidden: %v %+v", first.QuoteHidden, inv)
	}
	out, _ = runJSON[messagesOut](t, f, "show", thread(t, f, "invoice"), "-quoted")
	if m := out.Messages[0]; m.QuoteHidden || m.Body != "Total:\n42 EUR\nOn Mon, Shop wrote:\nInvoice 41 was paid." {
		t.Errorf("-quoted %+v", m)
	}
	order := thread(t, f, "parcel")
	out, _ = runJSON[messagesOut](t, f, "show", order)
	if m := out.Messages[0]; !m.QuoteHidden || m.Body != "Your parcel is on its way." {
		t.Errorf("plain text %+v", m)
	}
	if text, _, _ := f.run(t, "show", "-quoted", order); !strings.Contains(text,
		"\nYour parcel is on its way.\n\nOn Tue, Robin Vale wrote:\n> Where is order 7?\n>> Ordered on Monday\n") || strings.Contains(text, "hidden") {
		t.Errorf("-quoted:\n%s", text)
	}
	review := thread(t, f, "review")
	out, _ = runJSON[messagesOut](t, f, "show", review)
	if i := out.Messages[0].Invitation; i == nil || i.Summary != "Design review" || i.Method != "REQUEST" || i.Location != "Room 4" ||
		i.Start != stamp(time.Date(2026, 11, 10, 15, 0, 0, 0, time.UTC)) ||
		!slices.Equal(i.Attendees, []string{"Robin Vale <robin@vale.example> (needs-action)"}) {
		t.Errorf("invitation %+v", i)
	}
	start := time.Date(2026, 11, 10, 15, 0, 0, 0, time.UTC).Local()
	if text, _, _ := f.run(t, "show", review); !strings.Contains(text, "Invitation: Design review (request)\n"+
		"  When: "+start.Format("15:04")+"-"+start.Add(time.Hour).Format("15:04")+"\n  Where: Room 4\n  Organizer: Bo <bo@work.example>\n"+
		"  Attendees: Robin Vale <robin@vale.example> (needs-action)\n") {
		t.Errorf("invitation:\n%s", text)
	}
	out, _ = runJSON[messagesOut](t, f, "show", thread(t, f, "会议"))
	if m := out.Messages[0]; m.Downloaded || m.Snippet != "本周的会议纪要" || out.Account != "robin@outlook.example" {
		t.Errorf("Microsoft %+v", out)
	}
	trash, _ := runJSON[threadsOut](t, f, "search", "-folder", "trash")
	out, msg = runJSON[messagesOut](t, f, "show", fmt.Sprint(trash.Threads[0].Thread))
	if msg != "" || len(out.Messages) != 1 || out.Messages[0].Folder != "Trash" {
		t.Errorf("a thread in the trash: %+v %s", out, msg)
	}

	if _, errs, code := f.run(t, "show", "999999"); code != exitFailed || !strings.Contains(errs, "no thread") {
		t.Errorf("no thread: %d %q", code, errs)
	}
	for _, args := range [][]string{{}, {"lunch"}, {"1", "2"}} {
		if _, errs, code := f.run(t, append([]string{"show"}, args...)...); code != exitUsage || errs == "" {
			t.Errorf("%q: %d %q", args, code, errs)
		}
	}
}

func TestEvents(t *testing.T) {
	f := newFixture(t)
	out, msg := runJSON[eventsOut](t, f, "events", "-since", "2026-11-02", "-until", "2026-11-08")
	if msg != "" {
		t.Fatal(msg)
	}
	var got []string
	for _, e := range out.Events {
		got = append(got, e.Summary+" "+e.Start[:10])
	}
	if want := []string{"Gym 2026-11-03", "Dentist 2026-11-04", "Reading group 2026-11-05", "Trip 2026-11-06"}; !slices.Equal(got, want) {
		t.Fatalf("events %q", got)
	}
	if reading := out.Events[2]; reading.Calendar != "Lessons" || reading.Account != "" {
		t.Errorf("a subscribed calendar's %+v", reading)
	}
	trip := out.Events[3]
	if !trip.AllDay || trip.Start != "2026-11-06" || trip.End != "2026-11-07" || trip.Calendar != "Personal" || trip.Account != "robin.vale@gmail.example" {
		t.Errorf("all-day %+v", trip)
	}
	if !out.Events[0].Recurring || out.Events[1].Location != "Main St 1" || out.Events[1].Description != "Bring the card" {
		t.Errorf("events %+v", out.Events)
	}
	notes := strings.Join(out.Notes, "\n")
	if len(out.Notes) != 5 || !strings.Contains(notes, "Microsoft") || !strings.Contains(notes, "robin@vale.example: Fumi has synced no calendars") ||
		!strings.Contains(notes, "hidden in Fumi: Holidays") || !strings.Contains(notes, "Pending: Fumi has not read") ||
		!strings.Contains(notes, "subscribed calendars hidden in Fumi: Team") {
		t.Errorf("notes %q", out.Notes)
	}
	reading := time.Date(2026, 11, 5, 17, 0, 0, 0, time.UTC).Local()
	if text, _, _ := f.run(t, "events", "-since", "2026-11-05", "-until", "2026-11-05"); !strings.Contains(text,
		"  "+reading.Format("15:04")+"-"+reading.Add(time.Hour).Format("15:04")+"  Reading group (Lessons)\n") {
		t.Errorf("a subscribed calendar's event:\n%s", text)
	}

	text, errs, code := f.run(t, "events", "-since", "2026-11-02", "-until", "2026-11-08", "-account", "robin.vale@gmail.example")
	gym := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC).Local()
	dentist := time.Date(2026, 11, 4, 14, 0, 0, 0, time.UTC).Local()
	want := gym.Format("Mon 2006-01-02") + "\n  " + gym.Format("15:04") + "-" + gym.Add(time.Hour).Format("15:04") + "  Gym (Personal)\n" +
		dentist.Format("Mon 2006-01-02") + "\n  " + dentist.Format("15:04") + "-" + dentist.Add(time.Hour).Format("15:04") + "  Dentist @ Main St 1 (Personal)\n" +
		"Fri 2026-11-06\n  all day to Sat 2026-11-07  Trip (Personal)\n"
	if text != want || errs != "fumi: robin.vale@gmail.example: left out the calendars hidden in Fumi: Holidays\n" || code != 0 {
		t.Errorf("events: %d %q\n%s\nwant:\n%s", code, errs, text, want)
	}

	if text, errs, code := f.run(t, "events", "-since", "2026-11-09", "-until", "2026-11-09", "-account", "robin@outlook.example"); text != "" ||
		!strings.Contains(errs, "Microsoft") || !strings.Contains(errs, "no events") || code != 0 {
		t.Errorf("Microsoft: %d %q %q", code, text, errs)
	}
	for _, args := range [][]string{{"-since", "2026-11-05", "-until", "2026-11-01"}, {"-since", "monday"}, {"today"}} {
		if _, errs, code := f.run(t, append([]string{"events"}, args...)...); code != exitUsage || errs == "" {
			t.Errorf("%q: %d %q", args, code, errs)
		}
	}
}

// snapshot hashes every file of a folder.
func snapshot(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	m := map[string][32]byte{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		m[path] = sha256.Sum256(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The commands change no file of the profile, with Fumi running or not.
func TestReadOnly(t *testing.T) {
	f := newFixture(t)
	all := func() {
		t.Helper()
		for _, args := range [][]string{{"accounts"}, {"search", "lunch"}, {"show", thread(t, f, "lunch")}, {"events", "-since", "2026-11-02"}} {
			for _, json := range []bool{false, true} {
				if json {
					args = append(args, "-json")
				}
				if _, errs, code := f.run(t, args...); code != 0 {
					t.Errorf("%q: %d %s", args, code, errs)
				}
			}
		}
	}
	before := snapshot(t, f.dir)
	all()
	after := snapshot(t, f.dir)
	for path, sum := range before {
		// The WAL index of SQLite, where every reader keeps its read
		// marks, as Fumi's own reading connection does.
		if strings.HasSuffix(path, "-shm") {
			continue
		}
		if after[path] != sum {
			t.Errorf("%s changed", path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("%s was made", path)
		}
	}

	// Fumi running: its connection holds the cache open and writes.
	running, err := store.Open(filepath.Join(f.cache, "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer running.Close()
	boxes, _ := running.Mailboxes(f.imap.ID)
	if err := running.AddMessages([]store.Message{{Account: f.imap.ID, Mailbox: boxes[0].ID, UID: 9, MessageID: "new@x", Date: day0, Subject: "Fresh news"}}); err != nil {
		t.Fatal(err)
	}
	out, msg := runJSON[threadsOut](t, f, "search", "fresh")
	if msg != "" || len(out.Threads) != 1 {
		t.Errorf("beside a running Fumi: %+v %s", out, msg)
	}
	all()
}

func TestNoCache(t *testing.T) {
	f := newFixture(t)
	if err := os.RemoveAll(f.cache); err != nil {
		t.Fatal(err)
	}
	if _, errs, code := f.run(t, "search"); !strings.Contains(errs, "no mail") || code != exitFailed {
		t.Errorf("without a cache: %d %q", code, errs)
	}
	if _, err := os.Stat(f.cache); err == nil {
		t.Error("made a cache")
	}
	empty := t.TempDir()
	var o, e bytes.Buffer
	if code := Run([]string{"accounts"}, empty, &o, &e); !strings.Contains(e.String(), "no accounts") || code != exitFailed {
		t.Errorf("without accounts: %d %q", code, e.String())
	}
	if entries, _ := os.ReadDir(empty); len(entries) != 0 {
		t.Errorf("made %v", entries)
	}
}

func TestCommandLine(t *testing.T) {
	f := newFixture(t)
	if out, _, code := f.run(t); !strings.Contains(out, "usage: fumi") || code != 0 {
		t.Errorf("no command: %d %q", code, out)
	}
	if out, _, code := f.run(t, "help"); !strings.Contains(out, "search [query]") || code != 0 {
		t.Errorf("help: %d %q", code, out)
	}
	if _, errs, code := f.run(t, "serach", "lunch"); !strings.Contains(errs, `no command "serach"`) || code != exitUsage {
		t.Errorf("a mistyped command: %d %q", code, errs)
	}
	if _, errs, code := f.run(t, "search", "-h"); !strings.Contains(errs, "usage: fumi search") || !strings.Contains(errs, "-limit") || code != 0 {
		t.Errorf("-h: %d %q", code, errs)
	}
	// -profile after the command, and words after -- that look like flags:
	// -invoice leaves out what has the word.
	var o, e bytes.Buffer
	if code := Run([]string{"search", "-json", "-profile", f.dir, "--", "-invoice", "lunch"}, "", &o, &e); code != 0 || !strings.Contains(o.String(), "Lunch on Friday?") {
		t.Errorf("-profile after the command: %d %q %q", code, o.String(), e.String())
	}
}

// Dirs finds the folders where Fumi, through MyGo, keeps its files.
func TestDirs(t *testing.T) {
	home := t.TempDir()
	for _, v := range []string{"AppData", "LocalAppData", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "HOME"} {
		t.Setenv(v, filepath.Join(home, v))
	}
	mygo.App.SetName("Fumi")
	data, cache, err := Dirs("")
	if err != nil {
		t.Fatal(err)
	}
	wantData, _ := mygo.App.Path(mygo.PathUserData)
	wantCache, _ := mygo.App.Path(mygo.PathCache)
	if data != wantData || cache != wantCache {
		t.Errorf("Dirs: %s, %s; MyGo: %s, %s", data, cache, wantData, wantCache)
	}
	if data, cache, _ := Dirs(filepath.Join("D:", "portable", "data")); data != filepath.Join("D:", "portable", "data") || cache != filepath.Join(data, "cache") {
		t.Errorf("profile: %s, %s", data, cache)
	}

	// The cache where the user moved it, or before Fumi starts to move
	// it, where it still is.
	moved, pending := filepath.Join(home, "moved"), filepath.Join(home, "pending")
	for _, c := range []struct{ settings, want string }{
		{`{"CacheDir": "` + filepath.ToSlash(moved) + `"}`, moved},
		{`{"CacheDir": "` + filepath.ToSlash(moved) + `", "CacheFrom": "` + filepath.ToSlash(pending) + `"}`, pending},
		{`{`, wantCache},
	} {
		os.MkdirAll(wantData, 0o700)
		os.WriteFile(filepath.Join(wantData, "settings.json"), []byte(c.settings), 0o600)
		if _, cache, err := Dirs(""); err != nil || filepath.Clean(cache) != filepath.Clean(c.want) {
			t.Errorf("%s: %s, %v", c.settings, cache, err)
		}
	}
}

// A damaged settings file is an error of the commands that read it, which
// leave it as it is: Fumi keeps it aside itself.
func TestDamagedSettings(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.dir, "settings.json")
	if err := os.WriteFile(path, []byte("{\"Theme\": "), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errs, code := f.run(t, "events", "-since", "2026-11-02"); code != exitFailed || !strings.Contains(errs, "settings") {
		t.Errorf("events: %d %q", code, errs)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "{\"Theme\": " {
		t.Errorf("settings.json: %q, %v", b, err)
	}
	if exists := func() bool { _, err := os.Stat(path + ".bad"); return err == nil }(); exists {
		t.Error("kept aside as .bad")
	}
}

// A thread of only mail sent dates from it, as in:sent finds it.
func TestSearchSent(t *testing.T) {
	f := newFixture(t)
	st, err := store.Open(filepath.Join(f.cache, "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	boxes, _ := st.Mailboxes(f.imap.ID)
	var sent int64
	for _, b := range boxes {
		if b.Role == store.RoleSent {
			sent = b.ID
		}
	}
	err = st.AddMessages([]store.Message{{Account: f.imap.ID, Mailbox: sent, UID: 2, MessageID: "ask@vale", Date: day0.Add(5 * time.Hour),
		Subject: "Quick question", From: store.Address{Addr: "robin@vale.example"}}})
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	out, msg := runJSON[threadsOut](t, f, "search", "in:sent")
	var got string
	for _, th := range out.Threads {
		if th.Subject == "Quick question" {
			got = th.Date
		}
	}
	if msg != "" || !strings.HasPrefix(got, "2026-11-02") {
		t.Errorf("dated %q: %+v %s", got, out, msg)
	}
}
