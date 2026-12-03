package caldav

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/publicsuffix"

	"github.com/Bush2021/fumi/internal/backend"
)

// StatusError is a server's answer that is not a success.
type StatusError struct {
	Code int
	Text string // the start of the body
}

func (e *StatusError) Error() string {
	if e.Text == "" {
		return fmt.Sprintf("HTTP %d", e.Code)
	}
	return fmt.Sprintf("HTTP %d: %s", e.Code, e.Text)
}

// davHTTP signs the requests of a CalDAV client in and follows redirects
// itself: Go's client turns a PROPFIND redirected with 301, 302 or 303
// into a GET, and /.well-known/caldav usually redirects (RFC 6764).
type davHTTP struct {
	client *http.Client
	auth   func(*http.Request) error
	// trusted tells the addresses the credentials may go to.
	trusted func(*url.URL) bool
	// challenged signs a request in only once its host answers 401: the
	// search for the server asks hosts that may serve no calendars.
	challenged bool
	asked      map[string]bool // the hosts that answered 401
	// last is where the last request went, after its redirects.
	last *url.URL
}

func newDavHTTP(c *http.Client, auth func(*http.Request) error, trusted func(*url.URL) bool, challenged bool) *davHTTP {
	nc := *c
	nc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &davHTTP{client: &nc, auth: auth, trusted: trusted, challenged: challenged, asked: map[string]bool{}}
}

func (d *davHTTP) Do(req *http.Request) (*http.Response, error) {
	for range 8 {
		if d.trusted(req.URL) && (!d.challenged || d.asked[req.URL.Host]) {
			if err := d.auth(req); err != nil {
				return nil, err
			}
		}
		resp, err := d.client.Do(req)
		if err != nil {
			return nil, err
		}
		switch resp.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
			loc, err := resp.Location()
			resp.Body.Close()
			if err != nil {
				return nil, err
			}
			if !secure(loc) {
				return nil, fmt.Errorf("caldav: redirected to %s, without TLS", loc.Redacted())
			}
			if req, err = again(req, loc); err != nil {
				return nil, err
			}
			continue
		case http.StatusUnauthorized:
			resp.Body.Close()
			switch {
			case !d.trusted(req.URL):
				return nil, &StatusError{Code: resp.StatusCode}
			case d.challenged && !d.asked[req.URL.Host]:
				d.asked[req.URL.Host] = true
				if req, err = again(req, req.URL); err != nil {
					return nil, err
				}
				continue
			}
			return nil, backend.ErrAuth
		}
		if resp.StatusCode >= 400 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 600))
			resp.Body.Close()
			return nil, &StatusError{Code: resp.StatusCode, Text: strings.Join(strings.Fields(string(b)), " ")}
		}
		d.last = req.URL
		return resp, nil
	}
	return nil, errors.New("caldav: too many redirects")
}

// again is req to send once more, to u, without the credentials it had.
func again(req *http.Request, u *url.URL) (*http.Request, error) {
	next := req.Clone(req.Context())
	next.URL, next.Host = u, ""
	next.Header.Del("Authorization")
	if req.GetBody != nil {
		var err error
		if next.Body, err = req.GetBody(); err != nil {
			return nil, err
		}
	}
	return next, nil
}

// sameSite tells whether two hosts belong to one registered domain, as
// caldav.icloud.com and p25-caldav.icloud.com do. An IP address is only
// itself.
func sameSite(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if net.ParseIP(a) != nil || net.ParseIP(b) != nil {
		return false
	}
	sa, err := publicsuffix.EffectiveTLDPlusOne(a)
	if err != nil {
		return false
	}
	sb, err := publicsuffix.EffectiveTLDPlusOne(b)
	return err == nil && sa == sb
}

// secure tells whether a server's address keeps the password from others:
// over TLS, or on this computer.
func secure(u *url.URL) bool {
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	if u.Hostname() == "localhost" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback()
}
