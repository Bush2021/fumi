package caldav

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Bush2021/fumi/internal/backend"
)

func TestSameSite(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"caldav.icloud.com", "p25-caldav.icloud.com", true},
		{"imap.fastmail.com", "caldav.fastmail.com", true},
		{"IMAP.Example.com", "example.com", true},
		{"a.co.uk", "b.co.uk", false},
		{"example.com", "imap.fastmail.com", false},
		{"10.0.0.1", "10.0.0.2", false},
		{"127.0.0.1", "127.0.0.1", true},
		{"", "", false},
	} {
		if got := sameSite(c.a, c.b); got != c.want {
			t.Errorf("sameSite(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// The credentials go only to a trusted host, while the server is looked
// for once it asks for them, and never past a redirect to another site.
func TestCredentialsOnlyWhereTrusted(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	record := func(name string, r *http.Request) bool {
		_, _, ok := r.BasicAuth()
		mu.Lock()
		seen = append(seen, fmt.Sprint(name, " ", r.URL.Path, " ", ok))
		mu.Unlock()
		return ok
	}
	var web *httptest.Server
	mail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed := record("mail", r)
		switch {
		case r.URL.Path == "/away":
			http.Redirect(w, r, web.URL+"/elsewhere", http.StatusTemporaryRedirect)
		case !signed:
			w.Header().Set("WWW-Authenticate", `Basic realm="dav"`)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			// The request is sent again whole.
			if b, _ := io.ReadAll(r.Body); string(b) != "<propfind/>" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusMultiStatus)
		}
	}))
	t.Cleanup(mail.Close)
	web = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record("web", r)
		if r.URL.Path == "/.well-known/caldav" {
			http.Redirect(w, r, mail.URL+"/dav/", http.StatusMovedPermanently)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(web.Close)
	at, _ := url.Parse(mail.URL)
	trusted := func(u *url.URL) bool { return u.Host == at.Host }
	sign := func(r *http.Request) error { r.SetBasicAuth("me", "pw"); return nil }
	do := func(d *davHTTP, target string) error {
		req, _ := http.NewRequest("PROPFIND", target, strings.NewReader("<propfind/>"))
		resp, err := d.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMultiStatus {
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return nil
	}

	looking := newDavHTTP(&http.Client{}, sign, trusted, true)
	if err := do(looking, web.URL+"/.well-known/caldav"); err != nil {
		t.Error(err)
	}
	if err := do(looking, web.URL+"/private"); err == nil || errors.Is(err, backend.ErrAuth) {
		t.Errorf("an untrusted host's 401: %v", err)
	}
	set := newDavHTTP(&http.Client{}, sign, trusted, false)
	do(set, mail.URL+"/away")
	want := []string{"web /.well-known/caldav false", "mail /dav/ false", "mail /dav/ true", "web /private false",
		"mail /away true", "web /elsewhere false"}
	if !slices.Equal(seen, want) {
		t.Errorf("requests\n%q\nwant\n%q", seen, want)
	}
}
