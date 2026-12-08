package app

import (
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

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/webcal"
)

// memSecrets keeps secrets in memory, for tests that must not reach the
// system's credential store.
type memSecrets struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *memSecrets) Get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[key]
	if !ok {
		return nil, os.ErrNotExist
	}
	return []byte(v), nil
}

func (s *memSecrets) Set(key string, secret []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = string(secret)
	return nil
}

func (s *memSecrets) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, key)
	return nil
}

// canvasFeed is a Canvas feed with deadlines in the harness's week, as
// times in UTC and a day without DTEND.
const canvasFeed = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:icalendar-ruby\r\nCALSCALE:GREGORIAN\r\nMETHOD:PUBLISH\r\n" +
	"X-WR-CALNAME:Sam Doe Calendar (Canvas)\r\n" +
	"BEGIN:VEVENT\r\nDTSTAMP:20261120T153300Z\r\nUID:event-assignment-1\r\nDTSTART:20261126T045900Z\r\nDTEND:20261126T045900Z\r\n" +
	"SUMMARY:Essay 3 [WRIT110]\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nDTSTAMP:20261120T153300Z\r\nUID:event-assignment-2\r\nDTSTART:20261124T170000Z\r\nDTEND:20261124T170000Z\r\n" +
	"SUMMARY:Quiz 9 [COMP150]\r\nDESCRIPTION:Covers lists and maps.\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nDTSTAMP:20261120T153300Z\r\nUID:event-calendar-event-3\r\nDTSTART;VALUE=DATE:20261123\r\n" +
	"SUMMARY:Speech outline [SPCH120]\r\nEND:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

const feedPath = "/feeds/calendars/user_Zx9secretToken.ics"

func subscriptionHarness(t *testing.T, dark bool) (*harness, *httptest.Server) {
	h := calendarHarness(t, dark)
	h.secrets = &memSecrets{m: map[string]string{}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != feedPath {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("ETag", `"1"`)
		w.Write([]byte(canvasFeed))
	}))
	t.Cleanup(srv.Close)
	// Every httptest TLS server has the same certificate, which this client
	// takes.
	h.App.http = srv.Client()
	h.App.http.Timeout = 10 * time.Second
	t.Cleanup(func() {
		for _, r := range h.feeds {
			r.cancel()
		}
	})
	return h, srv
}

// subscribeTo fills the dialog and subscribes.
func subscribeTo(t *testing.T, h *harness, address, name string) {
	t.Helper()
	if err := h.tt.Click("订阅日历…"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.tt.Type(address)
	h.subForm.name.Set(name)
	h.settle()
	if err := h.tt.Click("订阅"); err != nil {
		t.Fatal(err)
	}
	h.settle()
}

func TestCalendarSubscribe(t *testing.T) {
	for _, dark := range []bool{false, true} {
		suffix := "-light"
		if dark {
			suffix = "-dark"
		}
		h, srv := subscriptionHarness(t, dark)
		if err := h.tt.Click("订阅日历…"); err != nil {
			t.Fatal(err)
		}
		h.settle()
		for _, s := range []string{"订阅日历", "日历地址", "名称"} {
			if !h.tt.HasText(s) {
				t.Errorf("the dialog lacks %q: %q", s, h.tt.Texts())
			}
		}
		h.shot(t, "calendar-subscribe"+suffix)
		h.tt.Type("webcal://example.instructure.com/feeds/calendars/user_…")
		h.subForm.name.Set("Canvas")
		h.settle()
		h.shot(t, "calendar-subscribe-filled"+suffix)
		h.subForm.address.Set(srv.URL + feedPath)
		h.settle()
		if err := h.tt.Click("订阅"); err != nil {
			t.Fatal(err)
		}
		h.settle()
		if h.subForm.open.Peek() {
			t.Fatalf("the dialog stays: %q", h.subForm.err.Peek())
		}
		for _, s := range []string{"订阅", "Canvas", "Essay 3 [WRIT110]", "Quiz 9 [COMP150]", "Speech outline [SPCH120]", "设计评审"} {
			if !h.tt.HasText(s) {
				t.Errorf("no %q in %q", s, h.tt.Texts())
			}
		}
		h.shot(t, "calendar-subscribed"+suffix)

		// The address is a secret: it is kept with the passwords, never in
		// settings.json or the cache.
		if len(h.settings.Subscriptions) != 1 {
			t.Fatalf("%+v", h.settings.Subscriptions)
		}
		sub := h.settings.Subscriptions[0]
		if b, err := h.secrets.Get(sub.SecretKey()); err != nil || string(b) != srv.URL+feedPath {
			t.Errorf("secret %q %v", b, err)
		}
		for _, f := range []string{filepath.Join(h.cacheDir, "settings.json"), h.subscriptionCache(sub.ID)} {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), "Zx9secret") {
				t.Errorf("%s holds the address", f)
			}
		}

		if err := h.tt.Click("Quiz 9 [COMP150]"); err != nil {
			t.Fatal(err)
		}
		h.settle()
		if !h.tt.HasText("Covers lists and maps.") {
			t.Errorf("details: %q", h.tt.Texts())
		}
		h.shot(t, "calendar-subscribed-details"+suffix)
	}
}

// Enter in either field subscribes, as the button does.
func TestCalendarSubscribeEnter(t *testing.T) {
	h, srv := subscriptionHarness(t, false)
	if err := h.tt.Click("订阅日历…"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.tt.Type(srv.URL + feedPath)
	h.tt.Key(0, ui.KeyEnter)
	h.settle()
	if h.subForm.open.Peek() || len(h.settings.Subscriptions) != 1 {
		t.Errorf("%q %+v", h.subForm.err.Peek(), h.settings.Subscriptions)
	}
}

// What a closed dialog asked does not land in the one opened after it.
func TestCalendarSubscribeClosed(t *testing.T) {
	h, srv := subscriptionHarness(t, false)
	release := make(chan struct{})
	slow := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
		w.Write([]byte(canvasFeed))
	}))
	defer slow.Close()
	defer close(release)
	if err := h.tt.Click("订阅日历…"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.subForm.address.Set(slow.URL + feedPath)
	h.settle()
	if err := h.tt.Click("订阅"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.Click("订阅日历…"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.subForm.open.Peek() || h.subForm.busy.Peek() || h.subForm.err.Peek() != "" || len(h.settings.Subscriptions) != 0 {
		t.Errorf("%+v %+v", h.subForm, h.settings.Subscriptions)
	}
	h.subForm.address.Set(srv.URL + feedPath)
	h.settle()
	if err := h.tt.Click("订阅"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.subForm.open.Peek() || len(h.settings.Subscriptions) != 1 {
		t.Errorf("%q %+v", h.subForm.err.Peek(), h.settings.Subscriptions)
	}
}

func TestCalendarSubscriptionHide(t *testing.T) {
	h, srv := subscriptionHarness(t, false)
	subscribeTo(t, h, srv.URL+feedPath, "")
	// Left blank, the name is the calendar's own.
	if !h.tt.HasText("Sam Doe Calendar (Canvas)") || !h.tt.HasText("Essay 3 [WRIT110]") {
		t.Fatalf("%q", h.tt.Texts())
	}
	if err := h.tt.Click("Sam Doe Calendar (Canvas)"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.tt.HasText("Essay 3 [WRIT110]") || !h.tt.HasText("设计评审") {
		t.Errorf("after hiding: %q", h.tt.Texts())
	}
}

func TestCalendarSubscribeErrors(t *testing.T) {
	h, srv := subscriptionHarness(t, false)
	if err := h.tt.Click("订阅日历…"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	for address, want := range map[string]string{
		"http://calendar.example.com/a.ics":  "日历地址要填完整，以 https:// 或 webcal:// 开头。",
		srv.URL + "/feeds/calendars/old.ics": "这个地址上没有日历。",
	} {
		h.subForm.address.Set(address)
		h.settle()
		if err := h.tt.Click("订阅"); err != nil {
			t.Fatal(err)
		}
		h.settle()
		if !h.subForm.open.Peek() || !h.tt.HasText(want) {
			t.Errorf("%s: %q", address, h.tt.Texts())
		}
	}
	h.shot(t, "calendar-subscribe-error")
	if len(h.settings.Subscriptions) != 0 {
		t.Errorf("%+v", h.settings.Subscriptions)
	}
}

func TestCalendarSubscriptionStatus(t *testing.T) {
	h, srv := subscriptionHarness(t, false)
	subscribeTo(t, h, srv.URL+feedPath, "Canvas")
	sub := h.settings.Subscriptions[0]
	h.feeds[sub.ID].status.Set(backend.Status{State: backend.Ready, Err: &webcal.StatusError{Code: http.StatusNotFound}})
	h.settle()
	// What was read stays, and the error says why no more comes.
	if !h.tt.HasText("这个地址上没有日历。") || !h.tt.HasText("Essay 3 [WRIT110]") {
		t.Errorf("%q", h.tt.Texts())
	}
	h.shot(t, "calendar-subscription-error")
	h.feeds[sub.ID].status.Set(backend.Status{State: backend.Ready, Err: &webcal.StatusError{Code: http.StatusServiceUnavailable}})
	h.settle()
	if !h.tt.HasText("日历没能同步：HTTP 503") {
		t.Errorf("%q", h.tt.Texts())
	}
	h.feeds[sub.ID].status.Set(backend.Status{State: backend.Offline})
	h.settle()
	if !h.tt.HasText("无法连接日历服务器。") {
		t.Errorf("%q", h.tt.Texts())
	}
}

func TestCalendarUnsubscribe(t *testing.T) {
	h, srv := subscriptionHarness(t, false)
	subscribeTo(t, h, srv.URL+feedPath, "Canvas")
	sub := h.settings.Subscriptions[0]
	if err := h.tt.RightClick("Canvas"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if err := h.tt.ChooseMenuItem("取消订阅…"); err != nil {
		t.Fatalf("%v: %q", err, h.tt.Menu())
	}
	h.settle()
	if !h.tt.HasText("取消订阅“Canvas”？") {
		t.Fatalf("%q", h.tt.Texts())
	}
	h.shot(t, "calendar-unsubscribe")
	if err := h.tt.Click("取消订阅"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if len(h.settings.Subscriptions) != 0 || h.tt.HasText("Canvas") || h.tt.HasText("Essay 3 [WRIT110]") {
		t.Errorf("%+v %q", h.settings.Subscriptions, h.tt.Texts())
	}
	if _, err := h.secrets.Get(sub.SecretKey()); err == nil {
		t.Error("the address is still kept")
	}
	waitGone(t, h.subscriptionCache(sub.ID))
}

// waitGone waits for a file to go, as a cache does once its engine ended,
// and to stay gone.
func waitGone(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s is still there", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(path); err == nil {
		t.Errorf("%s came back", path)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A check under way as the subscription goes leaves nothing behind.
func TestCalendarUnsubscribeChecking(t *testing.T) {
	h, srv := subscriptionHarness(t, false)
	subscribeTo(t, h, srv.URL+feedPath, "Canvas")
	sub := h.settings.Subscriptions[0]
	cache := h.subscriptionCache(sub.ID)
	asked, answer := make(chan struct{}), make(chan struct{})
	h.App.http = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		close(asked)
		<-answer
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(canvasFeed)), Request: r}, nil
	})}
	// Past its interval, the engine asks again as it starts.
	if err := os.Chtimes(cache, time.Time{}, time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	h.startSubscription(sub, nil)
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the engine did not ask")
	}
	h.unsubscribeCalendar(sub.ID)
	close(answer)
	waitGone(t, cache)
	h.settle()
	if h.tt.HasText("Essay 3 [WRIT110]") {
		t.Errorf("%q", h.tt.Texts())
	}
}
