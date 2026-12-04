// Package webcal keeps a calendar published at an address in step, as a
// subscription reads it (webcal:// or https://), in a file of the cache.
// The calendar is read only: the address gives it whole on each GET.
package webcal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/calendar"
	"github.com/Bush2021/fumi/internal/config"
)

// How often a calendar is checked: what it asks for with REFRESH-INTERVAL
// (RFC 7986) or X-PUBLISHED-TTL, within these bounds, or else Default.
// A day at most keeps a moved deadline from showing late; the ETag makes
// each check that finds nothing new cost little.
const (
	Default     = time.Hour
	minInterval = 15 * time.Minute
	maxInterval = 24 * time.Hour
	// firstRetry is the wait after the first failure that may pass by
	// itself, doubling each time up to Default.
	firstRetry = 5 * time.Second
)

// maxSize is the largest calendar read.
const maxSize = 32 << 20

var (
	// ErrAddress is an address, or a redirect, that is not https:// or
	// webcal://. The address carries a secret, which plain HTTP would show
	// on the way.
	ErrAddress = errors.New("webcal: the address is not https:// or webcal://")
	// ErrNotCalendar is an address that answers with something else, as a
	// sign-in page.
	ErrNotCalendar = errors.New("webcal: the address does not give a calendar")
	errTooLarge    = errors.New("webcal: the calendar is larger than 32 MB")
)

// StatusError is a server's answer that is neither the calendar nor 304.
type StatusError struct {
	Code int
	// RetryAfter is how long the server asks to be left alone
	// (Retry-After), or 0.
	RetryAfter time.Duration
}

func (e *StatusError) Error() string { return fmt.Sprintf("HTTP %d", e.Code) }

// Normalize returns the address to GET for one the user gives: webcal://
// is https://.
func Normalize(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", ErrAddress
	}
	switch strings.ToLower(u.Scheme) {
	case "webcal", "webcals", "https":
		u.Scheme = "https"
	default:
		return "", ErrAddress
	}
	return u.String(), nil
}

// Snapshot is a calendar as last read, and what the next GET asks with.
type Snapshot struct {
	ETag, Modified string
	// Checked is when the server last answered with the calendar or 304:
	// in the cache, the file's time, so that a 304 does not write the
	// calendar again.
	Checked  time.Time `json:"-"`
	Interval time.Duration
	Name     string // the calendar's own name, or ""
	Data     string
}

// Feed is what a calendar shows.
type Feed struct {
	Name   string
	Events []*calendar.Event
}

// Fetch reads the calendar at an address, asking only for a change since
// prev when there is one. changed tells the data is not prev's.
func Fetch(ctx context.Context, client *http.Client, address string, prev *Snapshot) (s *Snapshot, changed bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, false, ErrAddress
	}
	req.Header.Set("Accept", "text/calendar, */*;q=0.1")
	req.Header.Set("User-Agent", "Fumi")
	if prev != nil {
		if prev.ETag != "" {
			req.Header.Set("If-None-Match", prev.ETag)
		}
		if prev.Modified != "" {
			req.Header.Set("If-Modified-Since", prev.Modified)
		}
	}
	c := *client
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("webcal: too many redirects")
		}
		if req.URL.Scheme != "https" {
			return ErrAddress
		}
		// The address redirected from holds the secret.
		req.Header.Del("Referer")
		return nil
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, false, redact(err)
	}
	defer resp.Body.Close()
	now := time.Now()
	if resp.StatusCode == http.StatusNotModified && prev != nil {
		next := *prev
		next.Checked = now
		return &next, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, &StatusError{Code: resp.StatusCode, RetryAfter: retryAfter(resp.Header.Get("Retry-After"), now)}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return nil, false, redact(err)
	}
	if len(b) > maxSize {
		return nil, false, errTooLarge
	}
	// Without a byte order mark, the first line is BEGIN, which
	// withoutSource counts on.
	b = bytes.TrimPrefix(b, []byte("\xEF\xBB\xBF"))
	cal, err := decode(b)
	if err != nil {
		return nil, false, err
	}
	b = withoutSource(b)
	s = &Snapshot{ETag: resp.Header.Get("ETag"), Modified: resp.Header.Get("Last-Modified"), Checked: now,
		Interval: interval(cal), Name: name(cal), Data: string(b)}
	return s, prev == nil || prev.Data != s.Data, nil
}

// retryAfter reads a Retry-After header, as seconds or a date, up to a
// day.
func retryAfter(h string, now time.Time) time.Duration {
	if h == "" {
		return 0
	}
	var d time.Duration
	if n, err := strconv.Atoi(strings.TrimSpace(h)); err == nil {
		d = time.Duration(n) * time.Second
	} else if t, err := http.ParseTime(h); err == nil {
		d = t.Sub(now)
	}
	return min(max(d, 0), maxInterval)
}

// withoutSource takes out of a calendar the properties that may repeat
// its address, and so the secret in it, before the calendar is kept in
// the cache: SOURCE (RFC 7986) and Apple's X-ORIGINAL-URL. The rest
// stays as it came.
func withoutSource(b []byte) []byte {
	var out bytes.Buffer
	depth, drop := 0, false
	for line := range bytes.Lines(b) {
		if line[0] == ' ' || line[0] == '\t' {
			// A folded line goes with the one it continues.
			if !drop {
				out.Write(line)
			}
			continue
		}
		name := line
		if i := bytes.IndexAny(line, ";:"); i >= 0 {
			name = line[:i]
		}
		name = bytes.TrimSpace(name)
		switch {
		case bytes.EqualFold(name, []byte("BEGIN")):
			depth++
		case bytes.EqualFold(name, []byte("END")):
			depth--
		}
		drop = depth == 1 && (bytes.EqualFold(name, []byte("SOURCE")) || bytes.EqualFold(name, []byte("X-ORIGINAL-URL")))
		if !drop {
			out.Write(line)
		}
	}
	return out.Bytes()
}

// redact takes the path out of a request's error: a subscription's
// address holds its secret there, and the error may show or be logged.
func redact(err error) error {
	ue, ok := errors.AsType[*url.Error](err)
	if !ok {
		return err
	}
	c := *ue
	c.URL = "…"
	if u, perr := url.Parse(ue.URL); perr == nil && u.Host != "" {
		c.URL = u.Scheme + "://" + u.Host + "/…"
	}
	return &c
}

func decode(b []byte) (*ical.Calendar, error) {
	cal, err := ical.NewDecoder(bytes.NewReader(b)).Decode()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotCalendar, err)
	}
	return cal, nil
}

func name(cal *ical.Calendar) string {
	for _, p := range []string{"NAME", "X-WR-CALNAME"} {
		if s, err := cal.Props.Text(p); err == nil && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// interval is how often the calendar asks to be checked, within bounds.
func interval(cal *ical.Calendar) time.Duration {
	for _, n := range []string{"REFRESH-INTERVAL", "X-PUBLISHED-TTL"} {
		p := cal.Props.Get(n)
		if p == nil {
			continue
		}
		// X-PUBLISHED-TTL names no value type, and go-ical reads an
		// unknown property as text.
		d := ical.NewProp(n)
		d.Value = p.Value
		d.SetValueType(ical.ValueDuration)
		if v, err := d.Duration(); err == nil && v > 0 {
			return min(max(v, minInterval), maxInterval)
		}
	}
	return Default
}

// Parse reads the events of a snapshot.
func (s *Snapshot) Parse() (Feed, error) {
	cal, err := decode([]byte(s.Data))
	if err != nil {
		return Feed{Name: s.Name}, err
	}
	evs, err := calendar.Parse(cal)
	if errors.Is(err, calendar.ErrNoEvent) {
		err = nil
	}
	return Feed{Name: s.Name, Events: evs}, err
}

// Load reads a snapshot kept in a file.
func Load(path string) (*Snapshot, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	b, err := config.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	s.Checked = fi.ModTime()
	return &s, nil
}

// Save keeps a snapshot in a file, replacing it whole.
func (s *Snapshot) Save(path string) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return config.Rename(tmp, path)
}

// sameAs tells a snapshot that differs from o only in when it was
// checked.
func (s *Snapshot) sameAs(o *Snapshot) bool {
	c := *s
	c.Checked = o.Checked
	return c == *o
}

func (s *Snapshot) interval() time.Duration {
	if s == nil || s.Interval <= 0 {
		return Default
	}
	return s.Interval
}

// Config is what an engine needs.
type Config struct {
	// Label names the subscription in the log, never its address.
	Label string
	// Address returns the address to GET, kept with the passwords.
	Address func() (string, error)
	HTTP    *http.Client
	Cache   string
	// Start is the calendar just read, as subscribing reads it, which the
	// engine keeps in the cache and shows first; nil reads the cache.
	Start   *Snapshot
	Status  func(backend.Status)
	Changed func(Feed)
}

// Engine keeps one subscription's calendar in step.
type Engine struct {
	cfg   Config
	wake  chan struct{}
	retry time.Duration
}

func New(cfg Config) *Engine {
	return &Engine{cfg: cfg, wake: make(chan struct{}, 1), retry: firstRetry}
}

// Wake checks the calendar now if the last check failed: the network may
// be back. A calendar that was read, or a server that asked to wait, waits.
func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Run keeps the calendar until ctx is done.
func (e *Engine) Run(ctx context.Context) {
	snap := e.cfg.Start
	if snap != nil {
		e.keep(snap, nil)
	} else {
		var err error
		if snap, err = Load(e.cfg.Cache); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("subscription %s: cache: %v", e.cfg.Label, err)
		}
	}
	next := time.Now()
	if snap != nil {
		e.publish(snap)
		next = snap.Checked.Add(snap.interval())
	}
	if time.Until(next) > 0 {
		e.cfg.Status(backend.Status{State: backend.Ready})
	} else {
		e.cfg.Status(backend.Status{State: backend.Connecting})
	}
	failed := false
	retry := e.retry
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.wake:
			if !failed {
				continue
			}
		case <-time.After(time.Until(next)):
		}
		address, err := e.cfg.Address()
		if err != nil {
			e.cfg.Status(backend.Status{State: backend.Failed, Err: err})
			failed, next = true, time.Now().Add(maxInterval)
			continue
		}
		s, changed, err := Fetch(ctx, e.cfg.HTTP, address, snap)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("subscription %s: %v", e.cfg.Label, err)
		}
		se, status := errors.AsType[*StatusError](err)
		failed = err != nil
		switch {
		case err == nil:
			e.keep(s, snap)
			snap, retry = s, e.retry
			if changed {
				e.publish(snap)
			}
			e.cfg.Status(backend.Status{State: backend.Ready})
			next = time.Now().Add(snap.interval())
		case status && (se.Code == http.StatusTooManyRequests || se.Code >= 500):
			// The server is there but busy or failing, which it says. The
			// events last read stay.
			e.cfg.Status(backend.Status{State: backend.Ready, Err: err})
			wait := max(retry, se.RetryAfter)
			if se.Code == http.StatusTooManyRequests {
				wait = max(se.RetryAfter, time.Minute)
			}
			// A wait the server asked for, as a 429 does, holds against
			// Wake.
			failed = se.Code != http.StatusTooManyRequests && se.RetryAfter == 0
			next, retry = time.Now().Add(wait), min(retry*2, Default)
		case unreachable(err):
			e.cfg.Status(backend.Status{State: backend.Offline, Err: err})
			next, retry = time.Now().Add(retry), min(retry*2, Default)
		default:
			// The events last read stay, and the error shows until a check
			// goes through.
			e.cfg.Status(backend.Status{State: backend.Ready, Err: err})
			next = time.Now().Add(snap.interval())
		}
	}
}

// keep writes a snapshot to the cache. One that only says the calendar
// did not change since prev moves the file's time alone.
func (e *Engine) keep(s, prev *Snapshot) {
	if prev != nil && s.sameAs(prev) && os.Chtimes(e.cfg.Cache, time.Time{}, s.Checked) == nil {
		return
	}
	if err := s.Save(e.cfg.Cache); err != nil {
		log.Printf("subscription %s: cache: %v", e.cfg.Label, err)
	}
}

func (e *Engine) publish(s *Snapshot) {
	f, err := s.Parse()
	if err != nil {
		log.Printf("subscription %s: %v", e.cfg.Label, err)
	}
	e.cfg.Changed(f)
}

// unreachable tells an error of the way to the server, which may mend
// when the network does.
func unreachable(err error) bool {
	if errors.Is(err, ErrAddress) {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return true
	}
	_, ok := errors.AsType[net.Error](err)
	return ok
}
