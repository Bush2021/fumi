package cli

import (
	"flag"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/invite"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
)

type accountsOut struct {
	Accounts []accountOut `json:"accounts"`
	// Subscriptions are the calendars subscribed to, of no account.
	Subscriptions []subscriptionOut `json:"subscriptions,omitempty"`
}

type accountOut struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind"` // imap, gmail or microsoft
	Name      string        `json:"name,omitempty"`
	Email     string        `json:"email"`
	Aliases   []string      `json:"aliases,omitempty"`
	Folders   []folderOut   `json:"folders"`
	Calendars []calendarOut `json:"calendars,omitempty"`
	// Note says why the account's calendars are not there.
	Note string `json:"note,omitempty"`
}

type folderOut struct {
	Name   string `json:"name"`
	Role   string `json:"role,omitempty"` // inbox, sent, drafts, archive, junk, trash, all or flagged
	Unread int    `json:"unread,omitempty"`
}

type calendarOut struct {
	Name   string `json:"name"`
	Hidden bool   `json:"hidden,omitempty"` // left out of Fumi's 日历 page, and of events
}

type subscriptionOut struct {
	Name   string `json:"name"`
	Hidden bool   `json:"hidden,omitempty"`
	// Note says why its events are not there.
	Note string `json:"note,omitempty"`
}

func kind(a config.Account) string {
	switch a.Kind {
	case config.KindGmail:
		return "gmail"
	case config.KindGraph:
		return "microsoft"
	}
	return "imap"
}

func accountsFlags(fs *flag.FlagSet) func(*env, []string) error {
	return func(e *env, args []string) error {
		if len(args) > 0 {
			return usagef("accounts takes no arguments")
		}
		out, err := e.accounts()
		if err != nil {
			return err
		}
		if e.json {
			return e.writeJSON(out)
		}
		for _, a := range out.Accounts {
			fmt.Fprintf(e.out, "%s (%s)\n", a.Email, map[string]string{"imap": "IMAP", "gmail": "Gmail", "microsoft": "Microsoft"}[a.Kind])
			if len(a.Aliases) > 0 {
				fmt.Fprintf(e.out, "  also sends as %s\n", strings.Join(a.Aliases, ", "))
			}
			fmt.Fprintln(e.out, "  folders:")
			for _, f := range a.Folders {
				var about []string
				if f.Role != "" {
					about = append(about, f.Role)
				}
				if f.Unread > 0 {
					about = append(about, fmt.Sprintf("%d unread", f.Unread))
				}
				fmt.Fprintf(e.out, "    %s%s\n", f.Name, aside(about...))
			}
			if a.Note != "" {
				fmt.Fprintf(e.out, "  calendars: %s\n", a.Note)
				continue
			}
			fmt.Fprintln(e.out, "  calendars:")
			for _, c := range a.Calendars {
				hidden := ""
				if c.Hidden {
					hidden = aside("hidden in Fumi")
				}
				fmt.Fprintf(e.out, "    %s%s\n", c.Name, hidden)
			}
		}
		if len(out.Subscriptions) > 0 {
			fmt.Fprintln(e.out, "calendars subscribed to:")
			for _, s := range out.Subscriptions {
				var about []string
				if s.Hidden {
					about = append(about, "hidden in Fumi")
				}
				if s.Note != "" {
					about = append(about, s.Note)
				}
				fmt.Fprintf(e.out, "  %s%s\n", s.Name, aside(about...))
			}
		}
		return nil
	}
}

// aside writes words in parentheses after what they are about, or nothing
// without any.
func aside(words ...string) string {
	if len(words) == 0 {
		return ""
	}
	return " (" + strings.Join(words, ", ") + ")"
}

func (e *env) accounts() (accountsOut, error) {
	out := accountsOut{Accounts: []accountOut{}}
	list, err := e.profile.accounts()
	if err != nil {
		return out, err
	}
	settings, err := e.settings()
	if err != nil {
		return out, err
	}
	hidden := settings.HiddenCalendars
	st, err := e.open()
	if err != nil {
		return out, err
	}
	defer st.Close()
	for _, a := range list {
		acc := accountOut{ID: a.ID, Kind: kind(a), Name: a.Name, Email: a.Label(), Folders: []folderOut{}}
		for _, id := range a.Aliases {
			acc.Aliases = append(acc.Aliases, id.Email)
		}
		boxes, err := st.Mailboxes(a.ID)
		if err != nil {
			return out, err
		}
		for _, b := range boxes {
			if !b.NoSelect {
				acc.Folders = append(acc.Folders, folderOut{b.Name, b.Role, b.Unread})
			}
		}
		if a.Kind == config.KindGraph {
			acc.Note = "Fumi does not sync the calendars of Microsoft accounts"
		} else if cals, err := e.calendars(a.ID); err != nil {
			acc.Note = "cannot be read: " + err.Error()
		} else if len(cals) == 0 {
			acc.Note = "none synced"
		} else {
			for _, c := range cals {
				acc.Calendars = append(acc.Calendars, calendarOut{c.Name, slices.Contains(hidden, hiddenKey(a.ID, c.Path))})
			}
		}
		out.Accounts = append(out.Accounts, acc)
	}
	for _, s := range e.subscribed(settings) {
		x := subscriptionOut{Name: s.name, Hidden: s.hidden}
		switch {
		case s.err != nil:
			x.Note = "cannot be read: " + s.err.Error()
		case s.snap == nil:
			x.Note = "not read yet"
		}
		out.Subscriptions = append(out.Subscriptions, x)
	}
	return out, nil
}

const searchAbout = `Finds threads, the latest first. Queries work as in Fumi's search box and
Gmail: a message must have every word, whole or as its start. Use OR
between two terms for either, a leading - to leave one out, parentheses to
group, and double quotes for a phrase. Put -- before a query that starts
with -. Terms:
  from:ada  to:bo  cc:cy  with:ada  subject:invoice  filename:pdf
  is:unread  is:read  is:starred  has:attachment  in:sent
  after:2026-12-01  before:2026-12-08  newer_than:3d  older_than:1y
  larger:2M  smaller:500K
Words match subjects, names, addresses, and the text of messages Fumi has
downloaded. The trash and junk are searched only when -folder names them.
With no query, -folder, -since or -until, search lists the inboxes.`

type threadsOut struct {
	Threads []threadOut `json:"threads"`
	More    bool        `json:"more,omitempty"` // more threads match than -limit
}

type threadOut struct {
	Thread  int64  `json:"thread"`
	Account string `json:"account"`
	Subject string `json:"subject"`
	// From is the latest sender but the user.
	From string `json:"from,omitempty"`
	// Participants are the senders in the order they wrote; me is the user.
	Participants []string `json:"participants"`
	Date         string   `json:"date"` // the latest message's
	Messages     int      `json:"messages"`
	Unread       bool     `json:"unread,omitempty"`
	Starred      bool     `json:"starred,omitempty"`
	Attachments  bool     `json:"attachments,omitempty"`
	Snippet      string   `json:"snippet,omitempty"`

	date time.Time
}

type searchIn struct {
	query, account, folder, since, until string
	limit                                int
}

func searchFlags(fs *flag.FlagSet) func(*env, []string) error {
	var in searchIn
	fs.StringVar(&in.account, "account", "", "only the account with this `address` or ID")
	fs.StringVar(&in.folder, "folder", "", "only the folder with this `name` or role, as inbox, sent or trash")
	fs.StringVar(&in.since, "since", "", "only messages from this `day`, YYYY-MM-DD, or time in RFC 3339")
	fs.StringVar(&in.until, "until", "", "only messages up to this `day`, included, or before this time")
	fs.IntVar(&in.limit, "limit", 20, "list at most `n` threads")
	return func(e *env, args []string) error {
		in.query = strings.Join(args, " ")
		out, err := e.search(in)
		if err != nil {
			return err
		}
		if e.json {
			return e.writeJSON(out)
		}
		several := false
		for _, t := range out.Threads {
			several = several || t.Account != out.Threads[0].Account
		}
		width := 0
		for _, t := range out.Threads {
			width = max(width, len(strconv.FormatInt(t.Thread, 10)))
		}
		for _, t := range out.Threads {
			line := []string{fmt.Sprintf("%*d", width, t.Thread), clock(t.date)}
			if several {
				line = append(line, t.Account)
			}
			who := strings.Join(t.Participants, ", ")
			if t.Messages > 1 {
				who += fmt.Sprintf(" (%d)", t.Messages)
			}
			line = append(line, who, t.Subject)
			var marks []string
			for _, m := range []struct {
				on   bool
				name string
			}{{t.Unread, "unread"}, {t.Starred, "starred"}, {t.Attachments, "attachment"}} {
				if m.on {
					marks = append(marks, m.name)
				}
			}
			fmt.Fprintln(e.out, strings.Join(line, "  ")+aside(marks...))
			if t.Snippet != "" {
				fmt.Fprintf(e.out, "%*s  %s\n", width, "", t.Snippet)
			}
		}
		switch {
		case len(out.Threads) == 0:
			e.note("no threads match")
		case out.More:
			e.note("more threads match: -limit lists more")
		}
		return nil
	}
}

func (e *env) search(in searchIn) (threadsOut, error) {
	out := threadsOut{Threads: []threadOut{}}
	if in.limit <= 0 {
		return out, usagef("-limit: %d is not a number of threads", in.limit)
	}
	q := store.ParseQuery(in.query)
	var err error
	if q.Since, err = day("since", in.since, false); err != nil {
		return out, err
	}
	if q.Until, err = day("until", in.until, true); err != nil {
		return out, err
	}
	list, err := e.profile.accounts()
	if err != nil {
		return out, err
	}
	accs, err := pick(list, in.account)
	if err != nil {
		return out, err
	}
	st, err := e.open()
	if err != nil {
		return out, err
	}
	defer st.Close()

	folder := strings.TrimSpace(in.folder)
	if folder == "" && strings.TrimSpace(in.query) == "" && q.Since.IsZero() && q.Until.IsZero() {
		folder = store.RoleInbox
	}
	// The mailbox whose threads' rows show, per account: the folder's, or
	// 0 for every one but the trash and the junk.
	scope := map[string]int64{}
	if folder != "" {
		for _, a := range accs {
			boxes, err := st.Mailboxes(a.ID)
			if err != nil {
				return out, err
			}
			if b, ok := findFolder(boxes, folder); ok {
				q.Mailboxes = append(q.Mailboxes, b.ID)
				scope[a.ID] = b.ID
			}
		}
		if len(q.Mailboxes) == 0 {
			return out, usagef("no folder %q; fumi accounts lists the folders", folder)
		}
	}
	account := ""
	if len(accs) == 1 {
		account = accs[0].ID
	}
	hits, err := st.Search(account, q, in.limit+1)
	if err != nil {
		return out, err
	}
	if len(hits) > in.limit {
		hits, out.More = hits[:in.limit], true
	}
	threads := map[string][]int64{}
	for _, h := range hits {
		threads[h.Account] = append(threads[h.Account], h.Thread)
	}
	rows := map[int64]store.ThreadRow{}
	for acc, ids := range threads {
		got, err := st.ThreadRows(acc, scope[acc], ids)
		if err != nil {
			return out, err
		}
		maps.Copy(rows, got)
	}
	labels := labelsOf(list)
	for _, h := range hits {
		r, ok := rows[h.Thread]
		if !ok {
			continue
		}
		t := threadOut{Thread: r.Thread, Account: labels[h.Account], Subject: r.Subject, From: address(r.FromName, r.From),
			Date: stamp(r.Date), Messages: r.Count, Unread: r.Unread, Starred: r.Flagged, Attachments: r.Attachments,
			Snippet: r.Snippet, date: r.Date}
		for _, s := range r.Senders {
			if s == "" {
				s = "me"
			}
			t.Participants = append(t.Participants, s)
		}
		out.Threads = append(out.Threads, t)
	}
	return out, nil
}

// findFolder finds a folder by its name, its role or its own name after
// its parents'.
func findFolder(boxes []store.Mailbox, name string) (store.Mailbox, bool) {
	for _, by := range []func(store.Mailbox) string{
		func(b store.Mailbox) string { return b.Name },
		func(b store.Mailbox) string { return b.Role },
		store.Mailbox.Leaf,
	} {
		for _, b := range boxes {
			if !b.NoSelect && strings.EqualFold(by(b), name) {
				return b, true
			}
		}
	}
	return store.Mailbox{}, false
}

// address writes a name and an address as a header does.
func address(name, addr string) string {
	if name == "" || name == addr {
		return addr
	}
	if addr == "" {
		return name
	}
	return name + " <" + addr + ">"
}

func addresses(list []store.Address) []string {
	var out []string
	for _, a := range list {
		out = append(out, address(a.Name, a.Addr))
	}
	return out
}

type messagesOut struct {
	Thread   int64        `json:"thread"`
	Account  string       `json:"account"`
	Subject  string       `json:"subject"`
	Messages []messageOut `json:"messages"`
}

type messageOut struct {
	ID          int64           `json:"id"`
	Date        string          `json:"date"`
	From        string          `json:"from"`
	To          []string        `json:"to,omitempty"`
	Cc          []string        `json:"cc,omitempty"`
	Bcc         []string        `json:"bcc,omitempty"`
	ReplyTo     []string        `json:"reply_to,omitempty"`
	Subject     string          `json:"subject"`
	Folder      string          `json:"folder"`
	Unread      bool            `json:"unread,omitempty"`
	Starred     bool            `json:"starred,omitempty"`
	Answered    bool            `json:"answered,omitempty"`
	Draft       bool            `json:"draft,omitempty"`
	Attachments []attachmentOut `json:"attachments,omitempty"`
	Invitation  *invitationOut  `json:"invitation,omitempty"`
	// Downloaded tells a body Fumi downloaded. Without it, only Snippet
	// is known, until the user opens the message in Fumi.
	Downloaded bool   `json:"downloaded"`
	Body       string `json:"body,omitempty"` // the plain text, or the text of the HTML
	// QuoteHidden tells a body that ends before the quotation of earlier
	// messages it has, as Fumi's reader shows it; -quoted keeps it.
	QuoteHidden bool   `json:"quote_hidden,omitempty"`
	Snippet     string `json:"snippet,omitempty"`

	date time.Time
}

type attachmentOut struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size uint32 `json:"size"` // bytes, as encoded
}

type invitationOut struct {
	Method    string   `json:"method"` // REQUEST, REPLY, CANCEL or another iTIP method
	Summary   string   `json:"summary"`
	Start     string   `json:"start"`
	End       string   `json:"end"`
	AllDay    bool     `json:"all_day,omitempty"`
	Location  string   `json:"location,omitempty"`
	Organizer string   `json:"organizer,omitempty"`
	Attendees []string `json:"attendees,omitempty"` // each with their answer

	start, end time.Time
}

func showFlags(fs *flag.FlagSet) func(*env, []string) error {
	quoted := fs.Bool("quoted", false, "also show quoted earlier messages (hidden by default, as in Fumi)")
	return func(e *env, args []string) error {
		if len(args) != 1 {
			return usagef("show takes one thread, a number that fumi search lists")
		}
		id, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil {
			return usagef("%q is not a thread: fumi search lists their numbers", args[0])
		}
		out, err := e.show(id, *quoted)
		if err != nil {
			return err
		}
		if e.json {
			return e.writeJSON(out)
		}
		writeThread(e, out)
		return nil
	}
}

func (e *env) show(id int64, quoted bool) (messagesOut, error) {
	out := messagesOut{Thread: id, Messages: []messageOut{}}
	list, err := e.profile.accounts()
	if err != nil {
		return out, err
	}
	st, err := e.open()
	if err != nil {
		return out, err
	}
	defer st.Close()
	msgs, err := st.ThreadMessages(id, 0)
	if err != nil {
		return out, err
	}
	boxes := map[int64]store.Mailbox{}
	for _, a := range list {
		got, err := st.Mailboxes(a.ID)
		if err != nil {
			return out, err
		}
		for _, b := range got {
			boxes[b.ID] = b
		}
	}
	// A thread only in the trash or the junk.
	for _, b := range boxes {
		if len(msgs) > 0 {
			break
		}
		if b.Role == store.RoleTrash || b.Role == store.RoleJunk {
			if msgs, err = st.ThreadMessages(id, b.ID); err != nil {
				return out, err
			}
		}
	}
	if len(msgs) == 0 {
		return out, fmt.Errorf("no thread %d; fumi search lists the threads", id)
	}
	out.Account, out.Subject = labelsOf(list)[msgs[0].Account], msgs[0].Subject
	for _, m := range msgs {
		o := messageOut{ID: m.ID, Date: stamp(m.Date), From: address(m.From.Name, m.From.Addr),
			To: addresses(m.Recipients.To), Cc: addresses(m.Recipients.Cc), Bcc: addresses(m.Recipients.Bcc), ReplyTo: addresses(m.Recipients.ReplyTo),
			Subject: m.Subject, Folder: boxes[m.Mailbox].Name, Unread: m.Flags&store.Seen == 0, Starred: m.Flags&store.Flagged != 0,
			Answered: m.Flags&store.Answered != 0, Draft: m.Flags&store.Draft != 0, date: m.Date}
		for _, a := range m.Structure.Attachments {
			o.Attachments = append(o.Attachments, attachmentOut{a.Name, a.Type, a.Size})
		}
		b, ok, err := st.Body(m.ID)
		if err != nil {
			return out, err
		}
		if !m.HasBody || !ok {
			o.Snippet = m.Snippet
			out.Messages = append(out.Messages, o)
			continue
		}
		text, hidden := strings.ReplaceAll(b.Text, "\r\n", "\n"), false
		switch {
		case strings.TrimSpace(text) == "" && b.HTML != "":
			html := b.HTML
			if !quoted {
				if d := mailmime.Prepare(html, mailmime.Options{Trim: true}); d.Trimmed {
					html, hidden = d.HTML, true
				}
			}
			text = mailmime.HTMLText(html)
		case !quoted:
			text, hidden = trimQuote(text, m.Structure.Text != nil && m.Structure.Text.Flowed)
		}
		o.Body, o.QuoteHidden, o.Downloaded = tidy(text), hidden, true
		if b.Calendar != "" {
			if inv, err := invite.Parse(b.Calendar); err == nil {
				o.Invitation = invitationOf(inv)
			}
		}
		out.Messages = append(out.Messages, o)
	}
	return out, nil
}

// writeThread writes a thread for people: each message's headers, as
// mail has them, then its text.
func writeThread(e *env, t messagesOut) {
	n := fmt.Sprintf("%d messages", len(t.Messages))
	if len(t.Messages) == 1 {
		n = "1 message"
	}
	fmt.Fprintf(e.out, "thread %d in %s, %s\n", t.Thread, t.Account, n)
	for i, m := range t.Messages {
		fmt.Fprintf(e.out, "\n--- %d/%d ---\n", i+1, len(t.Messages))
		header := func(name string, values ...string) {
			if len(values) > 0 && values[0] != "" {
				fmt.Fprintf(e.out, "%s: %s\n", name, strings.Join(values, ", "))
			}
		}
		header("From", m.From)
		header("To", m.To...)
		header("Cc", m.Cc...)
		header("Bcc", m.Bcc...)
		header("Reply-To", m.ReplyTo...)
		header("Subject", m.Subject)
		header("Date", m.date.Local().Format("Mon 2006-01-02 15:04"))
		header("Folder", m.Folder)
		var flags []string
		for _, f := range []struct {
			on   bool
			name string
		}{{m.Unread, "unread"}, {m.Starred, "starred"}, {m.Answered, "answered"}, {m.Draft, "draft"}} {
			if f.on {
				flags = append(flags, f.name)
			}
		}
		header("Flags", flags...)
		for _, a := range m.Attachments {
			header("Attachment", fmt.Sprintf("%s (%s, %s)", a.Name, a.Type, size(a.Size)))
		}
		if inv := m.Invitation; inv != nil {
			header("Invitation", fmt.Sprintf("%s (%s)", inv.Summary, strings.ToLower(inv.Method)))
			header("  When", span(inv.start, inv.end, inv.AllDay))
			header("  Where", inv.Location)
			header("  Organizer", inv.Organizer)
			header("  Attendees", inv.Attendees...)
		}
		if !m.Downloaded {
			fmt.Fprintln(e.out, "\n(body not downloaded; opening the message in Fumi downloads it)")
			if m.Snippet != "" {
				fmt.Fprintln(e.out, m.Snippet)
			}
			continue
		}
		if m.Body != "" {
			fmt.Fprintf(e.out, "\n%s\n", m.Body)
		}
		if m.QuoteHidden {
			fmt.Fprintln(e.out, "[quoted text hidden; -quoted shows it]")
		}
	}
}

// trimQuote leaves out the quotation of earlier messages that plain text
// ends with, and the line introducing it, as Fumi's reader does until
// asked.
func trimQuote(text string, flowed bool) (string, bool) {
	blocks, trimmed := mailmime.Trim(mailmime.Blocks(text, flowed))
	if !trimmed {
		return text, false
	}
	var b strings.Builder
	for _, blk := range blocks {
		prefix := ""
		if blk.Depth > 0 {
			prefix = strings.Repeat(">", blk.Depth) + " "
		}
		for line := range strings.SplitSeq(blk.Text, "\n") {
			b.WriteString(prefix + line + "\n")
		}
	}
	return b.String(), true
}

var blankLines = regexp.MustCompile(`\n[ \t\x{a0}]*(?:\n[ \t\x{a0}]*)+\n`)

// tidy keeps one blank line where text has several, as HTML's text often
// does.
func tidy(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimSpace(blankLines.ReplaceAllString(s, "\n\n"))
}

func invitationOf(inv *invite.Invite) *invitationOut {
	o := &invitationOut{Method: inv.Method, Summary: inv.Summary, AllDay: inv.AllDay, Location: inv.Location,
		Organizer: address(inv.Organizer.Name, inv.Organizer.Addr), start: inv.Start, end: inv.End}
	o.Start, o.End = spanJSON(inv.Start, inv.End, inv.AllDay)
	for _, a := range inv.Attendees {
		s := address(a.Name, a.Addr)
		if a.Status != "" {
			s += " (" + strings.ToLower(a.Status) + ")"
		}
		o.Attendees = append(o.Attendees, s)
	}
	return o
}

// size is a number of bytes as people read it, as Fumi shows it.
func size(n uint32) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", (n+512)>>10)
	}
	return fmt.Sprintf("%d B", n)
}
