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
	p, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(p.Scheme, "mailto") {
		return "", "", "", false
	}
	addr, err = url.PathUnescape(p.Opaque)
	if err != nil || !strings.Contains(addr, "@") {
		return "", "", "", false
	}
	q := p.Query()
	return addr, q.Get("subject"), q.Get("body"), true
}
