// Package caldav keeps the calendars of an account in step with its CalDAV
// server (RFC 4791), Google's or a self-hosted one, in a file of the cache.
package caldav

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav/caldav"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/calendar"
	"github.com/Bush2021/fumi/internal/config"
)

// Calendar is a calendar of the account, with its events.
type Calendar struct {
	Path     string
	Name     string
	Color    string // #rrggbb as the server gives it, or ""
	ReadOnly bool
	Events   []*calendar.Event
}

var (
	// ErrNoServer is an account whose CalDAV server was not found.
	ErrNoServer = errors.New("caldav: no CalDAV server found for the address")
	// ErrScope is a Google account signed in without access to its
	// calendars: it signs in again.
	ErrScope = errors.New("caldav: the sign-in does not cover the calendars")
	// ErrDisabled is Google's CalDAV API turned off in the project of
	// Fumi's OAuth client.
	ErrDisabled = errors.New("caldav: the CalDAV API is not enabled in the Google Cloud project")
)

// GoogleURL is Google's CalDAV server. Discovery starts at its root: the
// principal (/caldav/v2/<address>/user) does not answer
// current-user-principal, and the root names it for the signed-in account.
const GoogleURL = "https://apidata.googleusercontent.com/caldav/v2/"

// Config is what an engine needs.
type Config struct {
	Account config.Account
	// URL is where the calendars are found: a server, a principal or a
	// calendar. Empty, the engine looks for the server of the address
	// (RFC 6764) and tells Found where it is.
	URL   string
	Found func(url string)
	HTTP  *http.Client
	// Auth signs a request in.
	Auth func(*http.Request) error
	// Cache is the file the calendars are kept in between runs.
	Cache   string
	Status  func(backend.Status)
	Changed func([]Calendar)
}

// poll is how often the calendars are synced: CalDAV tells no news.
const poll = 5 * time.Minute

// Engine syncs the calendars of one account.
type Engine struct {
	cfg  Config
	wake chan struct{}
	data cache
	// home is the account's calendar home, or the one calendar URL names.
	endpoint, home string
	single         bool
	// sites are the hosts whose registered domains get the credentials:
	// the calendar server's, or while it is looked for, the mail server's
	// and the one DNS names. The address's own domain may be a web host
	// of another company.
	sites      []string
	challenged bool
	reached    string // where discovery found the server, for Found
}

func New(cfg Config) *Engine {
	e := &Engine{cfg: cfg, wake: make(chan struct{}, 1)}
	if cfg.URL != "" {
		e.sites = []string{hostname(cfg.URL)}
	} else {
		e.sites, e.challenged = []string{cfg.Account.IMAP.Host}, true
	}
	return e
}

func hostname(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func (e *Engine) trusted(u *url.URL) bool {
	return slices.ContainsFunc(e.sites, func(h string) bool { return sameSite(u.Hostname(), h) })
}

// Wake syncs now.
func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Run syncs until ctx is done.
func (e *Engine) Run(ctx context.Context) {
	if err := e.data.load(e.cfg.Cache); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("calendar %s: cache: %v", e.cfg.Account.Label(), err)
	}
	if len(e.data.Calendars) > 0 {
		e.publish()
	}
	e.cfg.Status(backend.Status{State: backend.Connecting})
	wait := 5 * time.Second
	for ctx.Err() == nil {
		err := e.sync(ctx)
		if ctx.Err() != nil {
			return
		}
		next := poll
		switch {
		case err == nil:
			wait = 5 * time.Second
			e.cfg.Status(backend.Status{State: backend.Ready})
		case errors.Is(err, backend.ErrAuth), errors.Is(err, ErrScope), errors.Is(err, ErrDisabled), errors.Is(err, ErrNoServer):
			e.cfg.Status(backend.Status{State: backend.Failed, Err: err})
			next = 24 * time.Hour
		case transient(err):
			log.Printf("calendar %s: %v", e.cfg.Account.Label(), err)
			e.cfg.Status(backend.Status{State: backend.Offline, Err: err})
			next = wait
			wait = min(wait*2, poll)
		default:
			// The server answered, but not as asked: what it gave is kept,
			// and the error shows until a sync goes through.
			log.Printf("calendar %s: %v", e.cfg.Account.Label(), err)
			e.cfg.Status(backend.Status{State: backend.Ready, Err: err})
		}
		select {
		case <-ctx.Done():
			return
		case <-e.wake:
		case <-time.After(next):
		}
	}
}

func (e *Engine) client(endpoint string) (*caldav.Client, *davHTTP, error) {
	h := newDavHTTP(e.cfg.HTTP, e.cfg.Auth, e.trusted, e.challenged)
	c, err := caldav.NewClient(h, endpoint)
	return c, h, err
}

// sync reads the calendars of the account, and the events that changed in
// each since the last time.
func (e *Engine) sync(ctx context.Context) error {
	if e.home == "" {
		if err := e.discover(ctx); err != nil {
			return err
		}
	}
	c, _, err := e.client(e.endpoint)
	if err != nil {
		return err
	}
	var found []caldav.Calendar
	if e.single {
		var cal *caldav.Calendar
		if cal, err = c.FindCalendar(ctx, e.home); err == nil {
			found = []caldav.Calendar{*cal}
		}
	} else {
		found, err = c.FindCalendars(ctx, e.home)
	}
	if err != nil {
		return google(err)
	}
	changed := false
	cals := make([]stored, 0, len(found))
	for _, f := range found {
		if len(f.SupportedComponentSet) > 0 && !slices.Contains(f.SupportedComponentSet, ical.CompEvent) {
			continue
		}
		s := stored{Path: f.Path, Objects: map[string]object{}}
		if i := slices.IndexFunc(e.data.Calendars, func(o stored) bool { return o.Path == f.Path }); i >= 0 {
			s = e.data.Calendars[i]
		} else {
			changed = true
		}
		color := f.Color
		if len(color) == 9 {
			color = color[:7]
		}
		if s.Name != f.Name || s.Color != color || s.ReadOnly != f.ReadOnly {
			s.Name, s.Color, s.ReadOnly = f.Name, color, f.ReadOnly
			changed = true
		}
		cals = append(cals, s)
	}
	if len(cals) != len(e.data.Calendars) {
		changed = true
	}
	tokens := map[string]string{}
	for _, s := range e.data.Calendars {
		tokens[s.Path] = s.Token
	}
	var errs []error
	for i := range cals {
		ch, err := e.syncCalendar(ctx, c, &cals[i])
		if err != nil {
			if transient(err) {
				return err
			}
			errs = append(errs, err)
		}
		changed = changed || ch
	}
	e.data.Calendars = cals
	moved := slices.ContainsFunc(cals, func(s stored) bool { return s.Token != tokens[s.Path] })
	if changed || moved {
		if err := e.data.save(e.cfg.Cache); err != nil {
			log.Printf("calendar %s: cache: %v", e.cfg.Account.Label(), err)
		}
	}
	if changed {
		e.publish()
	}
	return google(errors.Join(errs...))
}

// discover finds the account's calendar home from cfg.URL, or from the
// address when it is empty.
func (e *Engine) discover(ctx context.Context) error {
	if e.cfg.URL != "" {
		return e.discoverAt(ctx, e.cfg.URL)
	}
	domain := config.Domain(e.cfg.Account.Email)
	var candidates []string
	if u, err := caldav.DiscoverContextURL(ctx, domain); err == nil {
		candidates = append(candidates, u)
		e.sites = append(e.sites, hostname(u))
	}
	candidates = append(candidates, "https://"+domain+"/.well-known/caldav")
	if h := e.cfg.Account.IMAP.Host; h != "" && h != domain {
		candidates = append(candidates, "https://"+h+"/.well-known/caldav")
	}
	for _, u := range candidates {
		err := e.discoverAt(ctx, u)
		if err == nil {
			if e.cfg.Found != nil {
				e.cfg.Found(e.reached)
			}
			return nil
		}
		if errors.Is(err, backend.ErrAuth) {
			return err
		}
	}
	return ErrNoServer
}

// discoverAt finds the calendar home from a server, a principal or a
// calendar's address.
func (e *Engine) discoverAt(ctx context.Context, start string) error {
	u, err := url.Parse(start)
	if err != nil {
		return err
	}
	if !secure(u) {
		return errors.New("caldav: " + u.Redacted() + " is not over TLS")
	}
	c, h, err := e.client(start)
	if err != nil {
		return err
	}
	principal, err := c.FindCurrentUserPrincipal(ctx)
	if err != nil {
		return google(err)
	}
	e.reached = h.last.String()
	// Later requests go where the redirects led, as the paths the server
	// answers with are on that host.
	at := *h.last
	at.Path, at.RawPath, at.RawQuery = "/", "", ""
	endpoint := at.String()
	if c, _, err = e.client(endpoint); err != nil {
		return err
	}
	if home, err := c.FindCalendarHomeSet(ctx, principal); err == nil && home != "" {
		e.endpoint, e.home, e.single = endpoint, home, false
		return nil
	}
	ok, err := isCalendar(ctx, h, e.reached)
	if err == nil && !ok {
		err = errors.New("caldav: " + e.reached + " is not a calendar")
	}
	if err == nil {
		e.endpoint, e.home, e.single = endpoint, h.last.Path, true
	}
	return google(err)
}

// isCalendar tells whether a resource is a calendar. go-webdav's
// FindCalendar takes any resource for one, as a principal.
func isCalendar(ctx context.Context, h *davHTTP, target string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, "PROPFIND", target, strings.NewReader(
		`<?xml version="1.0" encoding="utf-8"?><d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/></d:prop></d:propfind>`))
	if err != nil {
		return false, err
	}
	req.Header.Set("Depth", "0")
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	resp, err := h.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var ms struct {
		Types []struct {
			Names []struct {
				XMLName xml.Name
			} `xml:",any"`
		} `xml:"response>propstat>prop>resourcetype"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&ms); err != nil {
		return false, err
	}
	for _, t := range ms.Types {
		for _, n := range t.Names {
			if n.XMLName.Space == "urn:ietf:params:xml:ns:caldav" && n.XMLName.Local == "calendar" {
				return true, nil
			}
		}
	}
	return false, nil
}

// everything asks for whole objects with a bare calendar-data, which every
// server reads: Seznam answers 404 to one that lists allprop and allcomp.
var everything = caldav.CalendarCompRequest{}

// syncCalendar brings a calendar's objects up to date: with the changes
// since its sync token (RFC 6578), or all of them where the server keeps
// no tokens. It tells whether any changed.
func (e *Engine) syncCalendar(ctx context.Context, c *caldav.Client, s *stored) (bool, error) {
	if !s.NoSync {
		full := s.Token == ""
		resp, err := c.SyncCollection(ctx, s.Path, &caldav.SyncQuery{CompRequest: everything, SyncToken: s.Token})
		if err != nil && !full && !transient(err) {
			log.Printf("calendar %s: %s: sync token refused: %v", e.cfg.Account.Label(), s.Path, err)
			full = true
			resp, err = c.SyncCollection(ctx, s.Path, &caldav.SyncQuery{CompRequest: everything})
		}
		if err == nil {
			changed, err := e.apply(ctx, c, s, resp.Updated, resp.Deleted, full)
			if err == nil {
				s.Token = resp.SyncToken
			}
			return changed, err
		}
		if transient(err) {
			return false, err
		}
		log.Printf("calendar %s: %s: no sync tokens: %v", e.cfg.Account.Label(), s.Path, err)
		s.NoSync, s.Token = true, ""
	}
	// Servers without tokens are few; they send everything each time.
	objs, err := c.QueryCalendar(ctx, s.Path, &caldav.CalendarQuery{CompRequest: everything,
		CompFilter: caldav.CompFilter{Name: ical.CompCalendar, Comps: []caldav.CompFilter{{Name: ical.CompEvent}}}})
	if err != nil {
		return false, err
	}
	return e.apply(ctx, c, s, objs, nil, true)
}

// apply keeps the objects updated, fetching those whose data did not come
// and whose ETag is new, and forgets those deleted; full tells updated
// holds every object, and the others are gone.
func (e *Engine) apply(ctx context.Context, c *caldav.Client, s *stored, updated []caldav.CalendarObject, deleted []string, full bool) (bool, error) {
	changed := false
	var fetch []string
	seen := map[string]bool{}
	for _, o := range updated {
		seen[o.Path] = true
		old, ok := s.Objects[o.Path]
		if ok && o.ETag != "" && old.ETag == o.ETag {
			continue
		}
		if o.Data == nil {
			fetch = append(fetch, o.Path)
			continue
		}
		s.Objects[o.Path] = object{ETag: o.ETag, Data: o.Data}
		changed = true
	}
	for len(fetch) > 0 {
		n := min(len(fetch), 100)
		got, err := c.MultiGetCalendar(ctx, s.Path, &caldav.CalendarMultiGet{Paths: fetch[:n], CompRequest: everything})
		if err != nil {
			return changed, err
		}
		for _, o := range got {
			if o.Data != nil {
				s.Objects[o.Path] = object{ETag: o.ETag, Data: o.Data}
				changed = true
			}
		}
		fetch = fetch[n:]
	}
	for _, p := range deleted {
		if _, ok := s.Objects[p]; ok {
			delete(s.Objects, p)
			changed = true
		}
	}
	if full {
		for p := range s.Objects {
			if !seen[p] {
				delete(s.Objects, p)
				changed = true
			}
		}
	}
	return changed, nil
}

// publish parses the calendars' objects and hands them to the app.
func (e *Engine) publish() {
	e.cfg.Changed(e.data.calendars(func(p string, err error) {
		log.Printf("calendar %s: %s: %v", e.cfg.Account.Label(), p, err)
	}))
}

// Load reads the calendars an engine keeps in its cache file, as it last
// synced them.
func Load(path string) ([]Calendar, error) {
	var c cache
	if err := c.load(path); err != nil {
		return nil, err
	}
	return c.calendars(func(string, error) {}), nil
}

// calendars parses the objects kept, telling bad of those it cannot read.
func (c *cache) calendars(bad func(path string, err error)) []Calendar {
	out := make([]Calendar, 0, len(c.Calendars))
	for _, s := range c.Calendars {
		cal := Calendar{Path: s.Path, Name: s.Name, Color: s.Color, ReadOnly: s.ReadOnly}
		for p, o := range s.Objects {
			evs, err := calendar.Parse(o.Data)
			if err != nil && !errors.Is(err, calendar.ErrNoEvent) {
				bad(p, err)
			}
			cal.Events = append(cal.Events, evs...)
		}
		out = append(out, cal)
	}
	return out
}

// transient tells an error that trying again later may mend: the network,
// or the sign-in, rather than a server that does not do what was asked.
func transient(err error) bool {
	if errors.Is(err, backend.ErrAuth) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return true
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return true
	}
	if se, ok := errors.AsType[*StatusError](err); ok {
		return se.Code == http.StatusTooManyRequests || se.Code >= 500
	}
	return false
}

// google tells Google's refusals apart: a sign-in without the calendar
// scope, and an API turned off.
func google(err error) error {
	se, ok := errors.AsType[*StatusError](err)
	if !ok || se.Code != http.StatusForbidden {
		return err
	}
	switch t := strings.ToLower(se.Text); {
	case strings.Contains(t, "scope"), strings.Contains(t, "insufficientpermissions"):
		return ErrScope
	case strings.Contains(t, "service_disabled"), strings.Contains(t, "has not been used"), strings.Contains(t, "is disabled"):
		return ErrDisabled
	}
	return err
}

// cache is what the file of an account's calendars keeps.
type cache struct {
	Calendars []stored
}

type stored struct {
	Path, Name, Color string
	ReadOnly          bool
	Token             string
	// NoSync is a calendar whose server refused a sync token this run.
	NoSync  bool              `json:"-"`
	Objects map[string]object // by path
}

type object struct {
	ETag string
	Data *ical.Calendar
}

func (c *cache) load(path string) error {
	b, err := config.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, c); err != nil {
		c.Calendars = nil
		return err
	}
	for i := range c.Calendars {
		if c.Calendars[i].Objects == nil {
			c.Calendars[i].Objects = map[string]object{}
		}
	}
	return nil
}

func (c *cache) save(path string) error {
	b, err := json.Marshal(c)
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
