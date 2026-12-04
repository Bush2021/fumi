package webcal

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bush2021/fumi/internal/backend"
)

// feedServer serves a fixture at a secret path, with an ETag, and counts
// what it is asked.
type feedServer struct {
	*httptest.Server
	mu       sync.Mutex
	body     string
	etag     string
	gets     int
	notMod   int
	lastAsk  http.Header
	status   int
	retry    string // the Retry-After of an answer with status
	modified string
}

const secret = "/feeds/calendars/user_Zx9secretToken.ics"

func newFeedServer(t *testing.T, fixture string) *feedServer {
	b, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	f := &feedServer{body: string(b), etag: `W/"v1"`}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.gets++
		f.lastAsk = r.Header.Clone()
		if r.URL.Path != secret {
			http.NotFound(w, r)
			return
		}
		if f.status != 0 {
			if f.retry != "" {
				w.Header().Set("Retry-After", f.retry)
			}
			w.WriteHeader(f.status)
			return
		}
		if f.etag != "" && r.Header.Get("If-None-Match") == f.etag {
			f.notMod++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if f.modified != "" && f.etag == "" && r.Header.Get("If-Modified-Since") == f.modified {
			f.notMod++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if f.etag != "" {
			w.Header().Set("ETag", f.etag)
		}
		if f.modified != "" {
			w.Header().Set("Last-Modified", f.modified)
		}
		// Canvas answers with text/plain.
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte(f.body))
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *feedServer) address() string { return f.URL + secret }

// asked is how many requests came, and the last one's header.
func (f *feedServer) asked() (int, http.Header) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gets, f.lastAsk
}

func TestCanvas(t *testing.T) {
	f := newFeedServer(t, "canvas.ics")
	s, changed, err := Fetch(context.Background(), f.Client(), f.address(), nil)
	if err != nil || !changed {
		t.Fatal(err, changed)
	}
	if s.Name != "Sam Doe Calendar (Canvas)" || s.Interval != Default || s.ETag != `W/"v1"` {
		t.Errorf("%q %v %q", s.Name, s.Interval, s.ETag)
	}
	feed, err := s.Parse()
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]string{}
	for _, e := range feed.Events {
		occ := e.Between(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
		if len(occ) != 1 {
			t.Errorf("%s: %d occurrences", e.Summary, len(occ))
			continue
		}
		by[e.Summary] = occ[0].Start.UTC().Format(time.RFC3339) + " " + occ[0].End.UTC().Format(time.RFC3339)
		if e.AllDay != (e.Summary == "Reading Day [SPCH120]") {
			t.Errorf("%s: all day %v", e.Summary, e.AllDay)
		}
	}
	// A due date is a moment: it starts and ends at once.
	want := map[string]string{
		"Final Essay Draft [WRIT110-0101]":   "2026-12-05T04:59:00Z 2026-12-05T04:59:00Z",
		"Project 6 (Section 0104) [COMP150]": "2026-12-08T16:30:00Z 2026-12-08T16:30:00Z",
		"Final Exam [COMP150]":               "2026-12-10T15:00:00Z 2026-12-10T17:00:00Z",
	}
	for k, v := range want {
		if by[k] != v {
			t.Errorf("%s: %q, want %q", k, by[k], v)
		}
	}
	for _, e := range feed.Events {
		if e.AllDay {
			if !e.Start.Equal(time.Date(2026, 12, 9, 0, 0, 0, 0, time.Local)) || !e.End.Equal(time.Date(2026, 12, 10, 0, 0, 0, 0, time.Local)) {
				t.Errorf("reading day %v – %v", e.Start, e.End)
			}
		}
		if e.Summary == "Final Exam [COMP150]" && e.Location != "Room 120, 1 Example Way" {
			t.Errorf("location %q", e.Location)
		}
	}

	// Asked again, the server answers 304 and nothing changes.
	again, changed, err := Fetch(context.Background(), f.Client(), f.address(), s)
	if err != nil || changed || again.Data != s.Data || !again.Checked.After(s.Checked.Add(-time.Second)) {
		t.Fatal(err, changed)
	}
	if f.notMod != 1 || f.lastAsk.Get("If-None-Match") != `W/"v1"` {
		t.Errorf("304s %d, asked with %q", f.notMod, f.lastAsk.Get("If-None-Match"))
	}
}

func TestLastModified(t *testing.T) {
	f := newFeedServer(t, "canvas.ics")
	f.etag, f.modified = "", "Tue, 01 Dec 2026 10:00:00 GMT"
	s, _, err := Fetch(context.Background(), f.Client(), f.address(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, changed, err := Fetch(context.Background(), f.Client(), f.address(), s); err != nil || changed || f.notMod != 1 {
		t.Errorf("%v %v %d", err, changed, f.notMod)
	}
}

func TestZones(t *testing.T) {
	f := newFeedServer(t, "zoned.ics")
	s, _, err := Fetch(context.Background(), f.Client(), f.address(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// NAME (RFC 7986) is the name; REFRESH-INTERVAL wins over the TTL.
	if s.Name != "Swim schedule" || s.Interval != 6*time.Hour {
		t.Errorf("%q %v", s.Name, s.Interval)
	}
	feed, err := s.Parse()
	if err != nil {
		t.Fatal(err)
	}
	occ := feed.Events[0].Between(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	var got []string
	for _, o := range occ {
		got = append(got, o.Start.UTC().Format("01-02 15:04")+"+"+o.End.Sub(o.Start).String())
	}
	if strings.Join(got, ",") != "12-07 12:00+1h0m0s,12-09 12:00+1h0m0s,12-14 12:00+1h0m0s,12-16 12:00+1h0m0s" {
		t.Errorf("%q", got)
	}
}

func TestInterval(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"X-PUBLISHED-TTL:PT3H":                 3 * time.Hour,
		"REFRESH-INTERVAL;VALUE=DURATION:PT1M": minInterval,
		"REFRESH-INTERVAL;VALUE=DURATION:P1W":  maxInterval,
		"X-PUBLISHED-TTL:soon":                 Default,
	} {
		cal, err := decode([]byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:x\r\n" + in + "\r\nEND:VCALENDAR\r\n"))
		if err != nil {
			t.Fatal(err)
		}
		if got := interval(cal); got != want {
			t.Errorf("%s: %v, want %v", in, got, want)
		}
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"webcal://example.instructure.com/feeds/calendars/user_x.ics": "https://example.instructure.com/feeds/calendars/user_x.ics",
		" WEBCAL://example.com/a.ics ":                                "https://example.com/a.ics",
		"https://example.com/a.ics?key=1":                             "https://example.com/a.ics?key=1",
		"http://127.0.0.1:8080/a.ics":                                 "",
		"http://example.com/a.ics":                                    "",
		"ftp://example.com/a.ics":                                     "",
		"example.com/a.ics":                                           "",
		"":                                                            "",
	} {
		got, err := Normalize(in)
		if got != want || (want == "") != errors.Is(err, ErrAddress) {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}

func TestNotCalendar(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<!DOCTYPE html><html><body>Log in to Canvas</body></html>"))
	}))
	defer srv.Close()
	_, _, err := Fetch(context.Background(), srv.Client(), srv.URL+"/x.ics", nil)
	if !errors.Is(err, ErrNotCalendar) || unreachable(err) {
		t.Errorf("%v", err)
	}
}

// The address's path is its secret: no error says it.
func TestErrorsKeepSecret(t *testing.T) {
	f := newFeedServer(t, "canvas.ics")
	f.status = http.StatusNotFound
	_, _, err := Fetch(context.Background(), f.Client(), f.address(), nil)
	if se, ok := errors.AsType[*StatusError](err); !ok || se.Code != 404 || unreachable(err) {
		t.Errorf("%v", err)
	}
	f.Close()
	_, _, err = Fetch(context.Background(), http.DefaultClient, f.address(), nil)
	if err == nil || !unreachable(err) || strings.Contains(err.Error(), "Zx9secret") || strings.Contains(err.Error(), "feeds") {
		t.Errorf("%v", err)
	}
}

func TestRedirectToPlainHTTP(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("asked over plain HTTP: %s", r.URL)
	}))
	defer plain.Close()
	for _, to := range []string{"http://calendar.example.com", plain.URL} {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, to+secret, http.StatusFound)
		}))
		_, _, err := Fetch(context.Background(), srv.Client(), srv.URL+secret, nil)
		if !errors.Is(err, ErrAddress) || unreachable(err) || strings.Contains(err.Error(), "Zx9secret") {
			t.Errorf("%s: %v", to, err)
		}
		srv.Close()
	}
}

// A redirect to another server does not tell it the address redirected
// from.
func TestRedirectKeepsSecret(t *testing.T) {
	f := newFeedServer(t, "canvas.ics")
	from := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, f.address(), http.StatusFound)
	}))
	defer from.Close()
	if _, _, err := Fetch(context.Background(), from.Client(), from.URL+"/feeds/calendars/user_Other9Token.ics", nil); err != nil {
		t.Fatal(err)
	}
	if _, h := f.asked(); h.Get("Referer") != "" {
		t.Errorf("Referer %q", h.Get("Referer"))
	}
}

// SOURCE and X-ORIGINAL-URL repeat the address, and so stay out of the
// cache; the rest stays as it came.
func TestSourceNotKept(t *testing.T) {
	// A calendar may start with a byte order mark.
	for _, bom := range []string{"", "\xEF\xBB\xBF"} {
		f := newFeedServer(t, "canvas.ics")
		// Lines end as Canvas ends them, whatever a checkout made of the
		// fixture's.
		f.body = bom + strings.Replace(f.body, "METHOD:PUBLISH",
			"METHOD:PUBLISH\r\nSOURCE;VALUE=URI:https://example.instructure.com/feeds/calendars/\r\n user_Zx9secretToken.ics\r\nx-original-url:webcal://example.instructure.com"+secret, 1)
		if !strings.Contains(f.body, "SOURCE") {
			t.Fatal("no SOURCE in the fixture")
		}
		s, _, err := Fetch(context.Background(), f.Client(), f.address(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(s.Data, "Zx9secret") || strings.Contains(s.Data, "SOURCE") || strings.Contains(strings.ToUpper(s.Data), "X-ORIGINAL-URL") {
			t.Errorf("mark %q: %s", bom, s.Data)
		}
		feed, err := s.Parse()
		if err != nil || len(feed.Events) != 4 || !strings.Contains(s.Data, "URL;VALUE=URI:https://example.instructure.com/calendar") {
			t.Errorf("mark %q: %v, %d events", bom, err, len(feed.Events))
		}
	}
}

func TestTooLarge(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "BEGIN:VCALENDAR\r\n")
		io.CopyN(w, zeros{}, maxSize)
	}))
	defer srv.Close()
	if _, _, err := Fetch(context.Background(), srv.Client(), srv.URL+secret, nil); !errors.Is(err, errTooLarge) {
		t.Errorf("%v", err)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Duration{
		"":                              0,
		"120":                           2 * time.Minute,
		"Thu, 03 Dec 2026 12:30:00 GMT": 30 * time.Minute,
		"Thu, 03 Dec 2026 11:00:00 GMT": 0,
		"9999999":                       maxInterval,
		"soon":                          0,
	} {
		if got := retryAfter(in, now); got != want {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
}

type watcher struct {
	mu     sync.Mutex
	feeds  chan Feed
	status []backend.Status
}

func (w *watcher) config(f *feedServer, cache string) Config {
	return Config{Label: "test", Address: func() (string, error) { return f.address(), nil }, HTTP: f.Client(), Cache: cache,
		Status: func(s backend.Status) {
			w.mu.Lock()
			w.status = append(w.status, s)
			w.mu.Unlock()
		},
		Changed: func(feed Feed) { w.feeds <- feed }}
}

func (w *watcher) last() backend.Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.status) == 0 {
		return backend.Status{}
	}
	return w.status[len(w.status)-1]
}

func (w *watcher) wait(t *testing.T) Feed {
	t.Helper()
	select {
	case f := <-w.feeds:
		return f
	case <-time.After(5 * time.Second):
		t.Fatal("no feed")
	}
	return Feed{}
}

func TestEngine(t *testing.T) {
	f := newFeedServer(t, "canvas.ics")
	cache := filepath.Join(t.TempDir(), "calendars", "subscription-x.json")
	w := &watcher{feeds: make(chan Feed, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	e := New(w.config(f, cache))
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	feed := w.wait(t)
	if feed.Name != "Sam Doe Calendar (Canvas)" || len(feed.Events) != 4 {
		t.Errorf("%q, %d events", feed.Name, len(feed.Events))
	}
	cancel()
	<-done
	b, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "Zx9secret") {
		t.Error("the cache holds the address")
	}

	// Started again within the interval, it shows the cache and asks
	// nothing.
	gets, _ := f.asked()
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	w2 := &watcher{feeds: make(chan Feed, 4)}
	go New(w2.config(f, cache)).Run(ctx)
	if feed := w2.wait(t); len(feed.Events) != 4 {
		t.Errorf("%d events from the cache", len(feed.Events))
	}
	time.Sleep(200 * time.Millisecond)
	f.mu.Lock()
	n := f.gets
	f.mu.Unlock()
	if n != gets || w2.last().State != backend.Ready {
		t.Errorf("%d gets after %d, status %+v", n, gets, w2.last())
	}
	cancel()

	// Past the interval it asks again. A 304 leaves the calendar as it is
	// in the cache and moves only the file's time.
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(cache, time.Time{}, old); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	w3 := &watcher{feeds: make(chan Feed, 4)}
	go New(w3.config(f, cache)).Run(ctx)
	w3.wait(t)
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		n = f.notMod
		f.mu.Unlock()
		if fi, err := os.Stat(cache); n == 1 && err == nil && fi.ModTime().After(old.Add(time.Hour)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d 304s", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if after, err := os.ReadFile(cache); err != nil || !bytes.Equal(after, b) {
		t.Errorf("the cache changed: %v", err)
	}
}

// What subscribing just read is kept, and nothing is asked.
func TestEngineStart(t *testing.T) {
	f := newFeedServer(t, "canvas.ics")
	s, _, err := Fetch(context.Background(), f.Client(), f.address(), nil)
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(t.TempDir(), "s.json")
	w := &watcher{feeds: make(chan Feed, 4)}
	cfg := w.config(f, cache)
	cfg.Start = s
	go New(cfg).Run(t.Context())
	if feed := w.wait(t); len(feed.Events) != 4 {
		t.Errorf("%d events", len(feed.Events))
	}
	if kept, err := Load(cache); err != nil || kept.Data != s.Data {
		t.Errorf("%v", err)
	}
	if n, _ := f.asked(); n != 1 {
		t.Errorf("%d gets", n)
	}
}

func TestEngineNoAddress(t *testing.T) {
	f := newFeedServer(t, "canvas.ics")
	w := &watcher{feeds: make(chan Feed, 4)}
	cfg := w.config(f, filepath.Join(t.TempDir(), "s.json"))
	cfg.Address = func() (string, error) { return "", os.ErrNotExist }
	go New(cfg).Run(t.Context())
	deadline := time.Now().Add(5 * time.Second)
	for w.last().State != backend.Failed && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n, _ := f.asked(); n != 0 {
		t.Errorf("%d gets", n)
	}
	if s := w.last(); s.State != backend.Failed || !errors.Is(s.Err, os.ErrNotExist) {
		t.Errorf("%+v", s)
	}
}

// A server that fails says so, rather than the network, and is asked
// again sooner than the interval; one with too many requests waits a
// minute at least.
func TestEngineServerErrors(t *testing.T) {
	f := newFeedServer(t, "canvas.ics")
	f.status = http.StatusServiceUnavailable
	w := &watcher{feeds: make(chan Feed, 4)}
	e := New(w.config(f, filepath.Join(t.TempDir(), "s.json")))
	e.retry = 50 * time.Millisecond
	go e.Run(t.Context())
	deadline := time.Now().Add(5 * time.Second)
	for w.last().Err == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if s := w.last(); s.State != backend.Ready || s.Err == nil || s.Err.Error() != "HTTP 503" {
		t.Fatalf("%+v", s)
	}
	f.mu.Lock()
	f.status = 0
	f.mu.Unlock()
	if feed := w.wait(t); len(feed.Events) != 4 {
		t.Errorf("%d events", len(feed.Events))
	}

	g := newFeedServer(t, "canvas.ics")
	g.status = http.StatusTooManyRequests
	w = &watcher{feeds: make(chan Feed, 4)}
	e = New(w.config(g, filepath.Join(t.TempDir(), "s.json")))
	e.retry = 10 * time.Millisecond
	go e.Run(t.Context())
	time.Sleep(300 * time.Millisecond)
	g.mu.Lock()
	n := g.gets
	g.mu.Unlock()
	if n != 1 || w.last().Err == nil {
		t.Errorf("%d gets after 429, %+v", n, w.last())
	}

	// A wait the server asks for holds against Wake, which is for a
	// network that comes back.
	h := newFeedServer(t, "canvas.ics")
	h.status, h.retry = http.StatusServiceUnavailable, "3600"
	w = &watcher{feeds: make(chan Feed, 4)}
	e = New(w.config(h, filepath.Join(t.TempDir(), "s.json")))
	e.retry = 10 * time.Millisecond
	go e.Run(t.Context())
	deadline = time.Now().Add(5 * time.Second)
	for w.last().Err == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	e.Wake()
	time.Sleep(300 * time.Millisecond)
	if n, _ := h.asked(); n != 1 {
		t.Errorf("%d gets after a 503 that asked to wait, and a Wake", n)
	}
}

// Without the network, it says so and tries again soon, waiting longer
// each time.
func TestEngineOffline(t *testing.T) {
	f := newFeedServer(t, "canvas.ics")
	address := f.address()
	client := f.Client()
	f.Close()
	var mu sync.Mutex
	var asks []time.Time
	w := &watcher{feeds: make(chan Feed, 4)}
	cfg := Config{Label: "test", HTTP: client, Cache: filepath.Join(t.TempDir(), "s.json"),
		Address: func() (string, error) {
			mu.Lock()
			asks = append(asks, time.Now())
			mu.Unlock()
			return address, nil
		},
		Status: func(s backend.Status) {
			w.mu.Lock()
			w.status = append(w.status, s)
			w.mu.Unlock()
		},
		Changed: func(Feed) {}}
	e := New(cfg)
	e.retry = 40 * time.Millisecond
	go e.Run(t.Context())
	time.Sleep(500 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	// 0, 40, 120, 280 ms: each wait twice the one before.
	if len(asks) < 3 || len(asks) > 5 || w.last().State != backend.Offline {
		t.Fatalf("%d asks, %+v", len(asks), w.last())
	}
	if a, b := asks[1].Sub(asks[0]), asks[2].Sub(asks[1]); b < a*3/2 {
		t.Errorf("waits %v then %v", a, b)
	}
}

func TestEngineFailsAndWakes(t *testing.T) {
	f := newFeedServer(t, "canvas.ics")
	f.status = http.StatusNotFound
	w := &watcher{feeds: make(chan Feed, 4)}
	ctx := t.Context()
	e := New(w.config(f, filepath.Join(t.TempDir(), "s.json")))
	go e.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for w.last().Err == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if se, ok := errors.AsType[*StatusError](w.last().Err); !ok || se.Code != 404 {
		t.Fatalf("%+v", w.last())
	}
	f.mu.Lock()
	f.status = 0
	f.mu.Unlock()
	e.Wake()
	if feed := w.wait(t); len(feed.Events) != 4 {
		t.Errorf("%d events", len(feed.Events))
	}
	time.Sleep(50 * time.Millisecond)
	if s := w.last(); s.State != backend.Ready || s.Err != nil {
		t.Errorf("%+v", s)
	}
}
