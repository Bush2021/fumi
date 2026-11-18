// Package mailout makes and sends the user's mail: the MIME message of
// what the composer holds, the SMTP submission, and the outbox that keeps
// what is not sent yet across restarts.
package mailout

import (
	"bytes"
	"html"
	"maps"
	"mime"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Message is a mail to send.
type Message struct {
	From        *mail.Address
	To, Cc, Bcc []*mail.Address
	Subject     string
	Text, HTML  string // what the user wrote
	Quote       Quote  // the message replied to or forwarded, after it
	InReplyTo   string // without angle brackets
	References  []string
	Attachments []Attachment
	// Inline are the images the HTML shows by their Content-IDs, as
	// "cid:" URLs.
	Inline    []Inline
	MessageID string // made by Build when empty
	Date      time.Time
	// Calendar is an iTIP message of method CalendarMethod, as the answer
	// to an invitation, sent as the third alternative to the text.
	Calendar, CalendarMethod string
}

// Attachment is a file sent with a message.
type Attachment struct {
	Name, Type string
	Data       []byte
}

// Inline is an image in the HTML of a message, sent beside it in
// multipart/related.
type Inline struct {
	ContentID  string // without angle brackets
	Name, Type string
	Data       []byte
}

// Quote is the message a reply quotes or a forward carries, as it is
// appended below what the user wrote: never edited, so that its HTML goes
// out as it came.
type Quote struct {
	Intro      string // "On …, Ada wrote:", or the forward's header
	Text, HTML string // the original's bodies; HTML may be empty
	Forward    bool   // shown as is rather than as a quotation
	// Inline are the pictures the original's HTML shows by "cid:" URLs.
	Inline []Inline
}

// Recipients are the addresses a message goes to, Bcc included.
func (m Message) Recipients() []string {
	var out []string
	for _, l := range [][]*mail.Address{m.To, m.Cc, m.Bcc} {
		for _, a := range l {
			out = append(out, a.Address)
		}
	}
	return out
}

// Build writes the message as MIME: multipart/alternative of plain text
// and HTML, in multipart/mixed when it has attachments. The Bcc header is
// written only with bcc, for the copy kept in the Sent mailbox. It returns
// the message and its Message-ID.
func Build(m Message, bcc bool) ([]byte, string, error) {
	var h mail.Header
	if m.Date.IsZero() {
		m.Date = time.Now()
	}
	h.SetDate(m.Date)
	h.SetAddressList("From", []*mail.Address{m.From})
	h.SetAddressList("To", m.To)
	if len(m.Cc) > 0 {
		h.SetAddressList("Cc", m.Cc)
	}
	if bcc && len(m.Bcc) > 0 {
		h.SetAddressList("Bcc", m.Bcc)
	}
	h.SetSubject(m.Subject)
	if m.MessageID == "" {
		_, host, _ := strings.Cut(m.From.Address, "@")
		if err := h.GenerateMessageIDWithHostname(host); err != nil {
			return nil, "", err
		}
		m.MessageID, _ = h.MessageID()
	} else {
		h.SetMessageID(m.MessageID)
	}
	if m.InReplyTo != "" {
		h.SetMsgIDList("In-Reply-To", []string{m.InReplyTo})
	}
	if len(m.References) > 0 {
		h.SetMsgIDList("References", m.References)
	}
	h.Set("User-Agent", "Fumi")

	text, htmlBody := bodies(m)
	root := alternative(text, htmlBody, m)
	if len(m.Attachments) > 0 {
		root = multipart("multipart/mixed", append([]part{root}, attachmentParts(m.Attachments)...)...)
	}
	fields := root.header.Fields()
	for fields.Next() {
		h.Set(fields.Key(), fields.Value())
	}
	var buf bytes.Buffer
	w, err := message.CreateWriter(&buf, h.Header)
	if err != nil {
		return nil, "", err
	}
	if err := root.write(w); err != nil {
		return nil, "", err
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), m.MessageID, nil
}

// part is a MIME entity to write: a leaf of data, or a multipart of parts.
type part struct {
	header message.Header
	data   []byte
	parts  []part
}

func (p part) write(w *message.Writer) error {
	if len(p.parts) == 0 {
		_, err := w.Write(p.data)
		return err
	}
	for _, c := range p.parts {
		cw, err := w.CreatePart(c.header)
		if err != nil {
			return err
		}
		if err := c.write(cw); err != nil {
			return err
		}
		if err := cw.Close(); err != nil {
			return err
		}
	}
	return nil
}

func multipart(typ string, parts ...part) part {
	var h message.Header
	h.SetContentType(typ, nil)
	return part{header: h, parts: parts}
}

func textPart(typ, body string, params map[string]string) part {
	var h message.Header
	ps := map[string]string{"charset": "utf-8"}
	maps.Copy(ps, params)
	h.SetContentType(typ, ps)
	h.Set("Content-Transfer-Encoding", "quoted-printable")
	return part{header: h, data: []byte(body)}
}

// alternative is the text of a message: plain, then HTML with the images
// it shows, then an invitation's answer.
func alternative(text, htmlBody string, m Message) part {
	htmlPart := textPart("text/html", htmlBody, nil)
	if inline := slices.Concat(m.Inline, m.Quote.Inline); len(inline) > 0 {
		related := []part{htmlPart}
		for _, in := range inline {
			var h mail.AttachmentHeader
			h.SetContentType(orOctets(in.Type), nil)
			h.SetContentDisposition("inline", map[string]string{"filename": in.Name})
			h.Set("Content-ID", "<"+in.ContentID+">")
			h.Set("Content-Transfer-Encoding", "base64")
			related = append(related, part{header: h.Header, data: in.Data})
		}
		htmlPart = multipart("multipart/related", related...)
	}
	parts := []part{textPart("text/plain", text, nil), htmlPart}
	if m.Calendar != "" {
		parts = append(parts, textPart("text/calendar", m.Calendar, map[string]string{"method": m.CalendarMethod}))
	}
	return multipart("multipart/alternative", parts...)
}

func attachmentParts(list []Attachment) []part {
	var out []part
	for _, a := range list {
		var h mail.AttachmentHeader
		h.SetContentType(orOctets(a.Type), nil)
		h.SetFilename(a.Name)
		h.Set("Content-Transfer-Encoding", "base64")
		out = append(out, part{header: h.Header, data: a.Data})
	}
	return out
}

func orOctets(typ string) string {
	if typ == "" {
		return "application/octet-stream"
	}
	return typ
}

// bodies are the message's plain text and HTML, with the quote after what
// the user wrote.
func bodies(m Message) (string, string) {
	var text strings.Builder
	text.WriteString(strings.TrimRight(m.Text, "\n") + "\n")
	// The composer's paragraphs are lines, as in its editor; a reader's
	// default margins would open a blank line between each two.
	body := `<div class="fumi-body">` + m.HTML + "</div>"
	q := m.Quote
	if q.Intro != "" || q.Text != "" || q.HTML != "" {
		text.WriteString("\n" + q.Intro + "\n")
		original := strings.TrimRight(q.Text, "\n")
		if q.Forward {
			text.WriteString("\n" + original + "\n")
		} else {
			for line := range strings.SplitSeq(original, "\n") {
				if strings.HasPrefix(line, ">") {
					text.WriteString(">" + line + "\n")
				} else {
					text.WriteString("> " + line + "\n")
				}
			}
		}
		inner := bodyOf(q.HTML)
		if inner == "" {
			inner = "<div style=\"white-space:pre-wrap\">" + html.EscapeString(original) + "</div>"
		}
		body += "<br><div class=\"fumi-quote\"><div>" + html.EscapeString(q.Intro) + "</div>"
		if q.Forward {
			body += inner + "</div>"
		} else {
			body += "<blockquote type=\"cite\" style=\"margin:0 0 0 .8ex;border-left:1px solid #ccc;padding-left:1ex\">" + inner + "</blockquote></div>"
		}
	}
	return text.String(), "<!DOCTYPE html><html><head><meta charset=\"utf-8\"><style>.fumi-body p{margin:0}</style></head><body>" + body + "</body></html>"
}

// bodyOf returns what the body of an HTML document holds, without its
// scripts, to put inside another.
func bodyOf(src string) string {
	if strings.TrimSpace(src) == "" {
		return ""
	}
	doc, err := xhtml.Parse(strings.NewReader(src))
	if err != nil {
		return ""
	}
	var body *xhtml.Node
	var styles []*xhtml.Node
	var walk func(n *xhtml.Node)
	walk = func(n *xhtml.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			switch c.DataAtom {
			case atom.Script:
				n.RemoveChild(c)
			case atom.Body:
				body = c
				walk(c)
			case atom.Style:
				// A newsletter's styles live in its head.
				if n.DataAtom == atom.Head {
					styles = append(styles, c)
				}
			default:
				walk(c)
			}
			c = next
		}
	}
	walk(doc)
	if body == nil {
		return ""
	}
	var b strings.Builder
	for _, s := range styles {
		xhtml.Render(&b, s)
	}
	for c := body.FirstChild; c != nil; c = c.NextSibling {
		xhtml.Render(&b, c)
	}
	return b.String()
}

// NewMessageID makes a Message-ID for mail from addr, without angle
// brackets.
func NewMessageID(addr string) string {
	_, host, _ := strings.Cut(addr, "@")
	var h mail.Header
	h.GenerateMessageIDWithHostname(host)
	id, _ := h.MessageID()
	return id
}

// ReplySubject is the subject of a reply to a message of subject s.
func ReplySubject(s string) string {
	if hasPrefix(s, "re:", "回复:", "回复：", "答复:", "答复：") {
		return s
	}
	return "Re: " + s
}

// ForwardSubject is the subject of a forward of a message of subject s.
func ForwardSubject(s string) string {
	if hasPrefix(s, "fwd:", "fw:", "转发:", "转发：") {
		return s
	}
	return "Fwd: " + s
}

func hasPrefix(s string, prefixes ...string) bool {
	l := strings.ToLower(strings.TrimSpace(s))
	for _, p := range prefixes {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

// TypeOf guesses the media type of a file by its name.
func TypeOf(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		if t := mime.TypeByExtension(strings.ToLower(name[i:])); t != "" {
			return t
		}
	}
	return "application/octet-stream"
}
