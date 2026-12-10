package mailmime

import (
	"net/url"
	"strings"
)

// Unsubscribe is how a mailing list's message lets its reader leave the
// list (RFC 2369), and whether a POST to its web address does it at once
// (RFC 8058).
type Unsubscribe struct {
	Web      string // an https or http URL
	Mail     string // a mailto URL
	OneClick bool
}

// ParseUnsubscribe reads a List-Unsubscribe field, and tells whether its
// message has the List-Unsubscribe-Post field of one-click unsubscription.
func ParseUnsubscribe(field string, oneClick bool) Unsubscribe {
	var u Unsubscribe
	for {
		i := strings.IndexByte(field, '<')
		if i < 0 {
			break
		}
		j := strings.IndexByte(field[i:], '>')
		if j < 0 {
			break
		}
		raw := strings.Join(strings.Fields(field[i+1:i+j]), "")
		field = field[i+j+1:]
		p, err := url.Parse(raw)
		if err != nil {
			continue
		}
		switch strings.ToLower(p.Scheme) {
		case "https", "http":
			if u.Web == "" && p.Host != "" {
				u.Web = raw
			}
		case "mailto":
			if u.Mail == "" && p.Opaque != "" {
				u.Mail = raw
			}
		}
	}
	// One-click is defined for HTTPS alone.
	u.OneClick = oneClick && strings.HasPrefix(strings.ToLower(u.Web), "https:")
	return u
}

// IsOneClick tells the List-Unsubscribe-Post field of RFC 8058.
func IsOneClick(post string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(post), ""), "List-Unsubscribe=One-Click")
}

// MailTo reads a mailto URL into the address it writes to, and the
// subject and the body it asks for.
func MailTo(raw string) (addr, subject, body string, ok bool) {
	l, ok := ParseMailTo(raw)
	if !ok || len(l.To) == 0 || !strings.Contains(l.To[0], "@") {
		return "", "", "", false
	}
	return l.To[0], l.Subject, l.Body, true
}

// MailLink is the message a mailto URL asks to write (RFC 6068).
type MailLink struct {
	To, Cc, Bcc   []string
	Subject, Body string
}

// ParseMailTo reads a mailto URL. Its fields are percent-encoded, where a
// + is a plus, not a space as in a form.
func ParseMailTo(raw string) (MailLink, bool) {
	scheme, rest, ok := strings.Cut(raw, ":")
	if !ok || !strings.EqualFold(scheme, "mailto") {
		return MailLink{}, false
	}
	to, query, _ := strings.Cut(rest, "?")
	var l MailLink
	addrs := func(list *[]string, s string) bool {
		s, err := url.PathUnescape(s)
		if err != nil {
			return false
		}
		for a := range strings.SplitSeq(s, ",") {
			if a = strings.TrimSpace(a); a != "" {
				*list = append(*list, a)
			}
		}
		return true
	}
	if !addrs(&l.To, to) {
		return MailLink{}, false
	}
	for field := range strings.SplitSeq(query, "&") {
		name, value, _ := strings.Cut(field, "=")
		switch strings.ToLower(name) {
		case "to":
			ok = addrs(&l.To, value)
		case "cc":
			ok = addrs(&l.Cc, value)
		case "bcc":
			ok = addrs(&l.Bcc, value)
		case "subject", "body":
			v, err := url.PathUnescape(value)
			ok = err == nil
			if strings.EqualFold(name, "subject") {
				l.Subject = v
			} else {
				l.Body = strings.ReplaceAll(v, "\r\n", "\n")
			}
		}
		if !ok {
			return MailLink{}, false
		}
	}
	return l, true
}
