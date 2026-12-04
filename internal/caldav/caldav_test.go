package caldav

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav"
	"github.com/emersion/go-webdav/caldav"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
)

// memory is a CalDAV server's store of one user, with one calendar.
type memory struct {
	mu      sync.Mutex
	objects map[string]string // by path
	n       int
}

const (
	// go-webdav's server tells them apart by their depth.
	principal = "/me/"
	home      = "/me/calendars/"
	work      = "/me/calendars/work/"
)

func event(uid, summary, start string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:test\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20261101T000000Z\r\nSUMMARY:" + summary +
		"\r\nDTSTART:" + start + "\r\nDTEND:" + start + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
}

func (m *memory) put(path, data string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[path] = data
}

func (m *memory) CurrentUserPrincipal(context.Context) (string, error) { return principal, nil }
func (m *memory) CalendarHomeSetPath(context.Context) (string, error)  { return home, nil }
func (m *memory) CreateCalendar(context.Context, *caldav.Calendar) error {
	return webdav.NewHTTPError(http.StatusForbidden, nil)
}

func (m *memory) ListCalendars(context.Context) ([]caldav.Calendar, error) {
	return []caldav.Calendar{{Path: work, Name: "工作", Color: "#FF8800FF", SupportedComponentSet: []string{"VEVENT"}}}, nil
}

func (m *memory) GetCalendar(_ context.Context, path string) (*caldav.Calendar, error) {
	if path != work {
		return nil, webdav.NewHTTPError(http.StatusNotFound, nil)
	}
	cals, _ := m.ListCalendars(nil)
	return &cals[0], nil
}

func (m *memory) object(path string) (*caldav.CalendarObject, error) {
	data, ok := m.objects[path]
	if !ok {
		return nil, webdav.NewHTTPError(http.StatusNotFound, nil)
	}
	cal, err := ical.NewDecoder(strings.NewReader(data)).Decode()
	if err != nil {
		return nil, err
	}
	return &caldav.CalendarObject{Path: path, ETag: fmt.Sprintf("%x", len(data)) + "-" + fmt.Sprint(strings.Count(data, "a")), Data: cal}, nil
}

func (m *memory) GetCalendarObject(_ context.Context, path string, _ *caldav.CalendarCompRequest) (*caldav.CalendarObject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.n++
	return m.object(path)
}

func (m *memory) ListCalendarObjects(_ context.Context, path string, _ *caldav.CalendarCompRequest) ([]caldav.CalendarObject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []caldav.CalendarObject
	for p := range m.objects {
		if strings.HasPrefix(p, path) {
			o, err := m.object(p)
			if err != nil {
				return nil, err
			}
			out = append(out, *o)
		}
	}
	return out, nil
}

func (m *memory) QueryCalendarObjects(ctx context.Context, path string, _ *caldav.CalendarQuery) ([]caldav.CalendarObject, error) {
	return m.ListCalendarObjects(ctx, path, nil)
}

func (m *memory) PutCalendarObject(context.Context, string, *ical.Calendar, *caldav.PutCalendarObjectOptions) (*caldav.CalendarObject, error) {
	return nil, webdav.NewHTTPError(http.StatusForbidden, nil)
}

func (m *memory) DeleteCalendarObject(context.Context, string) error {
	return webdav.NewHTTPError(http.StatusForbidden, nil)
}

// server serves m to the user me, password pw. /.well-known/caldav
// redirects with 301, as many servers do.
func server(t *testing.T, m *memory, report http.HandlerFunc) *httptest.Server {
	h := &caldav.Handler{Backend: m}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "me" || p != "pw" {
			w.Header().Set("WWW-Authenticate", `Basic realm="dav"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/.well-known/caldav" {
			http.Redirect(w, r, principal, http.StatusMovedPermanently)
			return
		}
		if report != nil && r.Method == "REPORT" {
			body, _ := io.ReadAll(r.Body)
			if bytes.Contains(body, []byte("sync-collection")) {
				r.Body = io.NopCloser(bytes.NewReader(body))
				report(w, r)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

type run struct {
	e       *Engine
	changed chan []Calendar
	status  chan backend.Status
}

func start(t *testing.T, url, password, cache string) *run {
	r := &run{changed: make(chan []Calendar, 8), status: make(chan backend.Status, 16)}
	r.e = New(Config{
		Account: config.Account{Email: "me@example.com"},
		URL:     url,
		HTTP:    &http.Client{Timeout: 10 * time.Second},
		Auth: func(req *http.Request) error {
			req.SetBasicAuth("me", password)
			return nil
		},
		Cache:   cache,
		Status:  func(s backend.Status) { r.status <- s },
		Changed: func(c []Calendar) { r.changed <- c },
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go r.e.Run(ctx)
	return r
}

func (r *run) next(t *testing.T) []Calendar {
	t.Helper()
	select {
	case c := <-r.changed:
		return c
	case <-time.After(10 * time.Second):
		t.Fatal("no calendars")
	}
	return nil
}

func (r *run) until(t *testing.T, state backend.State) backend.Status {
	t.Helper()
	for {
		select {
		case s := <-r.status:
			if s.State == state {
				return s
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("never reached state %d", state)
		}
	}
}

func summaries(cals []Calendar) string {
	var out []string
	for _, c := range cals {
		for _, e := range c.Events {
			out = append(out, e.Summary)
		}
	}
	return strings.Join(sorted(out), ",")
}

func sorted(s []string) []string {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
	return s
}

// A server without sync tokens: found through /.well-known/caldav, synced
// by ETags, and read again from the cache file at the next start.
func TestSyncByETag(t *testing.T) {
	m := &memory{objects: map[string]string{work + "a.ics": event("a", "评审", "20261120T060000Z")}}
	srv := server(t, m, nil)
	cache := filepath.Join(t.TempDir(), "cal.json")
	r := start(t, srv.URL+"/.well-known/caldav", "pw", cache)
	cals := r.next(t)
	if len(cals) != 1 || cals[0].Name != "工作" || cals[0].Color != "#FF8800" || summaries(cals) != "评审" {
		t.Fatalf("%+v", cals)
	}
	r.until(t, backend.Ready)

	m.put(work+"b.ics", event("b", "周会", "20261121T060000Z"))
	m.mu.Lock()
	delete(m.objects, work+"a.ics")
	m.n = 0
	m.mu.Unlock()
	r.e.Wake()
	if got := summaries(r.next(t)); got != "周会" {
		t.Errorf("after the change: %s", got)
	}
	r.until(t, backend.Ready)
	if cals, err := Load(cache); err != nil || len(cals) != 1 || cals[0].Name != "工作" || summaries(cals) != "周会" {
		t.Errorf("loaded %+v, %v", cals, err)
	}

	srv.Close()
	again := start(t, srv.URL, "pw", cache)
	if got := summaries(again.next(t)); got != "周会" {
		t.Errorf("from the cache: %s", got)
	}
}

func TestWrongPassword(t *testing.T) {
	srv := server(t, &memory{objects: map[string]string{}}, nil)
	r := start(t, srv.URL, "nope", filepath.Join(t.TempDir(), "cal.json"))
	if s := r.until(t, backend.Failed); s.Err != backend.ErrAuth {
		t.Errorf("error %v", s.Err)
	}
}

// Google answers a token without the calendar scope with a GData error
// that does not say "scope".
func TestGoogleInsufficientPermissions(t *testing.T) {
	body := `<?xml version="1.0" encoding="UTF-8"?> <errors xmlns="http://schemas.google.com/g/2005"> <error><domain>GData</domain><code>insufficientPermissions</code><internalReason>InsufficientPermission</internalReason> </error> </errors>`
	if err := google(&StatusError{Code: http.StatusForbidden, Text: body}); err != ErrScope {
		t.Errorf("error %v", err)
	}
}

// A server with sync tokens: the changes since the last token, and a full
// sync again when the server no longer takes it.
func TestSyncCollection(t *testing.T) {
	m := &memory{objects: map[string]string{
		work + "a.ics": event("a", "评审", "20261120T060000Z"),
		work + "b.ics": event("b", "周会", "20261121T060000Z"),
	}}
	var mu sync.Mutex
	var tokens []string
	srv := server(t, m, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		token := ""
		if _, after, ok := bytes.Cut(body, []byte("sync-token>")); ok {
			rest := after
			token = string(rest[:bytes.IndexByte(rest, '<')])
		}
		mu.Lock()
		tokens = append(tokens, token)
		mu.Unlock()
		if bytes.Contains(body, []byte("allprop")) {
			// Seznam answers 404 to it.
			t.Errorf("the sync asks for allprop: %s", body)
		}
		var resp string
		switch {
		case token == "" && len(tokens) > 1:
			resp = `<d:response><d:href>` + work + `b.ics</d:href><d:propstat><d:prop><d:getetag>"2"</d:getetag></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>` +
				`<d:sync-token>t3</d:sync-token>`
		case token == "":
			resp = `<d:response><d:href>` + work + `a.ics</d:href><d:propstat><d:prop><d:getetag>"1"</d:getetag></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>` +
				`<d:response><d:href>` + work + `b.ics</d:href><d:propstat><d:prop><d:getetag>"2"</d:getetag></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>` +
				`<d:sync-token>t1</d:sync-token>`
		case token == "t1":
			resp = `<d:response><d:href>` + work + `a.ics</d:href><d:status>HTTP/1.1 404 Not Found</d:status></d:response><d:sync-token>t2</d:sync-token>`
		default:
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `<?xml version="1.0"?><d:error xmlns:d="DAV:"><d:valid-sync-token/></d:error>`)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		io.WriteString(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`+resp+`</d:multistatus>`)
	})
	r := start(t, srv.URL, "pw", filepath.Join(t.TempDir(), "cal.json"))
	if got := summaries(r.next(t)); got != "周会,评审" {
		t.Fatalf("first sync: %s", got)
	}
	r.until(t, backend.Ready)
	m.put(work+"a.ics", "gone") // only the token says what changed
	r.e.Wake()
	if got := summaries(r.next(t)); got != "周会" {
		t.Errorf("after the deletion: %s", got)
	}
	r.until(t, backend.Ready)
	r.e.Wake()
	r.until(t, backend.Ready)
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(tokens, "|"); got != "|t1|t2|" {
		t.Errorf("tokens sent %q, want the expired t2 followed by a full sync", got)
	}
}

// A server that knows the user but finds no calendars of theirs is not
// where they are, and the search goes on to the next one.
func TestDiscoverWithoutCalendars(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, _ := io.ReadAll(r.Body); !bytes.Contains(b, []byte("current-user-principal")) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		io.WriteString(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>/</d:href><d:propstat><d:prop>`+
			`<d:current-user-principal><d:href>/me/</d:href></d:current-user-principal></d:prop><d:status>HTTP/1.1 200 OK</d:status>`+
			`</d:propstat></d:response></d:multistatus>`)
	}))
	t.Cleanup(srv.Close)
	e := New(Config{Account: config.Account{Email: "me@example.com"}, URL: srv.URL, HTTP: &http.Client{Timeout: 10 * time.Second},
		Auth: func(*http.Request) error { return nil }})
	if err := e.discoverAt(context.Background(), srv.URL); err == nil {
		t.Errorf("found calendars at %q", e.home)
	}
}

// noHome is a server that tells no calendar home: an address that names a
// calendar finds it alone, and one that names no calendar finds none.
type noHome struct{ memory }

func (*noHome) CalendarHomeSetPath(context.Context) (string, error) {
	return "", webdav.NewHTTPError(http.StatusNotFound, nil)
}

func TestDiscoverOneCalendar(t *testing.T) {
	srv := httptest.NewServer(&caldav.Handler{Backend: &noHome{memory{objects: map[string]string{}}}})
	t.Cleanup(srv.Close)
	e := New(Config{Account: config.Account{Email: "me@example.com"}, URL: srv.URL, HTTP: &http.Client{Timeout: 10 * time.Second},
		Auth: func(*http.Request) error { return nil }})
	if err := e.discoverAt(context.Background(), srv.URL+work); err != nil || !e.single || e.home != work {
		t.Errorf("at the calendar: %v, home %q", err, e.home)
	}
	e.home, e.single = "", false
	if err := e.discoverAt(context.Background(), srv.URL); err == nil {
		t.Errorf("at the root: found %q", e.home)
	}
}
