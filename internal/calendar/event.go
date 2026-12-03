// Package calendar reads the events of iCalendar objects (RFC 5545), as
// calendar servers keep them and invitations carry them, and lists the
// times a recurring one happens.
package calendar

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"
)

// Event is an event of a calendar: one that happens once, a recurring
// series, or one occurrence of a series changed on its own.
type Event struct {
	UID         string
	Summary     string
	Location    string
	Description string
	Organizer   string // the organizer's name, or address
	// Start and End are those of the first occurrence. An all-day event's
	// are midnights in the local time, End the day after the last.
	Start, End time.Time
	AllDay     bool
	Recurs     bool
	Cancelled  bool

	rules *rrule.Set
	// changed are the occurrences changed on their own, by the Unix time
	// of the start their RECURRENCE-ID names.
	changed map[int64]*Event
}

// Occurrence is a time an event happens.
type Occurrence struct {
	*Event
	Start, End time.Time
}

// ErrNoEvent is a calendar without an event.
var ErrNoEvent = errors.New("calendar: no event")

// Parse reads the events of a calendar object: one per UID, with the
// occurrences changed on their own inside it.
func Parse(cal *ical.Calendar) ([]*Event, error) {
	z := zonesOf(cal)
	byUID := map[string]*Event{}
	var order []string
	type change struct {
		at int64 // the start its RECURRENCE-ID names
		ev *Event
	}
	var changed []change
	var errs []error
	for _, comp := range cal.Children {
		if comp.Name != ical.CompEvent {
			continue
		}
		ev, recurrenceID, err := z.event(comp)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !recurrenceID.IsZero() {
			ev.Recurs = true
			changed = append(changed, change{recurrenceID.Unix(), ev})
			continue
		}
		if _, ok := byUID[ev.UID]; !ok {
			order = append(order, ev.UID)
		}
		byUID[ev.UID] = ev
	}
	var out []*Event
	for _, uid := range order {
		out = append(out, byUID[uid])
	}
	for _, c := range changed {
		if master, ok := byUID[c.ev.UID]; ok && master.rules != nil {
			if master.changed == nil {
				master.changed = map[int64]*Event{}
			}
			master.changed[c.at] = c.ev
			continue
		}
		// An occurrence the user was invited to alone, without its series.
		out = append(out, c.ev)
	}
	if len(out) == 0 && len(errs) == 0 {
		return nil, ErrNoEvent
	}
	return out, errors.Join(errs...)
}

// ParseEvent reads one VEVENT of a calendar object on its own, as an
// invitation carries it.
func ParseEvent(cal *ical.Calendar, comp *ical.Component) (*Event, error) {
	ev, recurrenceID, err := zonesOf(cal).event(comp)
	if err != nil {
		return nil, err
	}
	if !recurrenceID.IsZero() {
		ev.Recurs = true
	}
	return ev, nil
}

// Between returns the occurrences of the event that overlap the time from
// from to to, in order.
func (e *Event) Between(from, to time.Time) []Occurrence {
	if e.Cancelled {
		return nil
	}
	var out []Occurrence
	if e.rules == nil {
		if overlaps(e.Start, e.End, from, to) {
			out = append(out, Occurrence{e, e.Start, e.End})
		}
		return out
	}
	d := e.End.Sub(e.Start)
	days := dayCount(e.Start, e.End)
	for _, t := range e.rules.Between(from.Add(-d), to, true) {
		if _, ok := e.changed[t.Unix()]; ok {
			continue
		}
		end := t.Add(d)
		if e.AllDay {
			end = t.AddDate(0, 0, days)
		}
		if overlaps(t, end, from, to) {
			out = append(out, Occurrence{e, t, end})
		}
	}
	for _, c := range e.changed {
		if !c.Cancelled && overlaps(c.Start, c.End, from, to) {
			out = append(out, Occurrence{c, c.Start, c.End})
		}
	}
	slices.SortFunc(out, func(a, b Occurrence) int { return a.Start.Compare(b.Start) })
	return out
}

// overlaps tells whether an occurrence from s to end overlaps the time
// from from to to. One without length overlaps it when it starts in it.
func overlaps(s, end, from, to time.Time) bool {
	if !end.After(s) {
		return !s.Before(from) && s.Before(to)
	}
	return s.Before(to) && end.After(from)
}

// dayCount is the number of days an all-day event from s to end covers,
// whatever the shifts of daylight saving time between them.
func dayCount(s, end time.Time) int {
	y1, m1, d1 := s.Date()
	y2, m2, d2 := end.Date()
	return int(time.Date(y2, m2, d2, 0, 0, 0, 0, time.UTC).Sub(time.Date(y1, m1, d1, 0, 0, 0, 0, time.UTC)).Hours() / 24)
}

// zones are the locations of the TZIDs an object defines in its
// VTIMEZONEs, for names Go's database does not know.
type zones map[string]*time.Location

func zonesOf(cal *ical.Calendar) zones {
	z := zones{}
	for _, comp := range cal.Children {
		if comp.Name != ical.CompTimezone {
			continue
		}
		id, _ := comp.Props.Text(ical.PropTimezoneID)
		for _, part := range comp.Children {
			if part.Name != "STANDARD" {
				continue
			}
			if p := part.Props.Get(ical.PropTimezoneOffsetTo); p != nil {
				if off, ok := parseOffset(p.Value); ok {
					z[id] = time.FixedZone(id, off)
				}
			}
		}
	}
	return z
}

// Location returns the location of a TZID: a name of Go's database, a
// Windows name, or one the object defines (as Outlook's "Customized Time
// Zone"), whose standard offset it takes. A TZID none of them knows, or
// none, is the local time.
func Location(tzid string, defined map[string]*time.Location) *time.Location {
	if tzid == "" {
		return time.Local
	}
	if loc, err := time.LoadLocation(tzid); err == nil {
		return loc
	}
	if name, ok := windowsZones[tzid]; ok {
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	// Old Mozilla names, as "/mozilla.org/20050126_1/Europe/Berlin".
	if parts := strings.Split(tzid, "/"); len(parts) > 2 {
		if loc, err := time.LoadLocation(strings.Join(parts[len(parts)-2:], "/")); err == nil {
			return loc
		}
	}
	if loc := defined[tzid]; loc != nil {
		return loc
	}
	return time.Local
}

func (z zones) location(tzid string) *time.Location { return Location(tzid, z) }

// times reads a property of dates or date-times, which may hold several
// separated by commas, as EXDATE does. date tells they are dates.
func (z zones) times(p *ical.Prop) (out []time.Time, date bool, err error) {
	loc := z.location(p.Params.Get(ical.ParamTimezoneID))
	date = p.ValueType() == ical.ValueDate
	for v := range strings.SplitSeq(p.Value, ",") {
		t, isDate, err := parseTime(v, loc)
		if err != nil {
			return nil, false, err
		}
		date = date || isDate
		out = append(out, t)
	}
	return out, date, nil
}

func (z zones) time(p *ical.Prop) (time.Time, bool, error) {
	ts, date, err := z.times(p)
	if err != nil {
		return time.Time{}, false, err
	}
	if len(ts) == 0 {
		return time.Time{}, false, fmt.Errorf("calendar: %s has no value", p.Name)
	}
	return ts[0], date, nil
}

// parseTime reads a date (at midnight, local), a UTC date-time or one in
// loc.
func parseTime(v string, loc *time.Location) (time.Time, bool, error) {
	switch {
	case len(v) == 8:
		t, err := time.ParseInLocation("20060102", v, time.Local)
		return t, true, err
	case strings.HasSuffix(v, "Z"):
		t, err := time.Parse("20060102T150405Z", v)
		return t, false, err
	}
	t, err := time.ParseInLocation("20060102T150405", v, loc)
	return t, false, err
}

// event reads a VEVENT, and the start its RECURRENCE-ID names when it is
// an occurrence changed on its own.
func (z zones) event(comp *ical.Component) (*Event, time.Time, error) {
	text := func(name string) string {
		s, _ := comp.Props.Text(name)
		return s
	}
	ev := &Event{UID: text(ical.PropUID), Summary: text(ical.PropSummary), Location: text(ical.PropLocation),
		Description: text(ical.PropDescription), Cancelled: strings.EqualFold(text(ical.PropStatus), "CANCELLED")}
	if o := comp.Props.Get(ical.PropOrganizer); o != nil {
		ev.Organizer = o.Params.Get(ical.ParamCommonName)
		if ev.Organizer == "" {
			ev.Organizer = strings.TrimPrefix(strings.TrimPrefix(o.Value, "mailto:"), "MAILTO:")
		}
	}
	p := comp.Props.Get(ical.PropDateTimeStart)
	if p == nil {
		return nil, time.Time{}, fmt.Errorf("calendar: event %q has no start", ev.UID)
	}
	var err error
	if ev.Start, ev.AllDay, err = z.time(p); err != nil {
		return nil, time.Time{}, err
	}
	switch {
	case comp.Props.Get(ical.PropDateTimeEnd) != nil:
		if ev.End, _, err = z.time(comp.Props.Get(ical.PropDateTimeEnd)); err != nil {
			return nil, time.Time{}, err
		}
	case comp.Props.Get(ical.PropDuration) != nil:
		d, err := comp.Props.Get(ical.PropDuration).Duration()
		if err != nil {
			return nil, time.Time{}, err
		}
		ev.End = ev.Start.Add(d)
		if ev.AllDay && d%(24*time.Hour) == 0 {
			ev.End = ev.Start.AddDate(0, 0, int(d/(24*time.Hour)))
		}
	case ev.AllDay:
		ev.End = ev.Start.AddDate(0, 0, 1)
	default:
		ev.End = ev.Start
	}
	if ev.End.Before(ev.Start) {
		ev.End = ev.Start
	}
	if ev.AllDay && !ev.End.After(ev.Start) {
		// A date that ends where it starts is still that day (RFC 5545
		// 3.6.1 gives a date without DTEND one day).
		ev.End = ev.Start.AddDate(0, 0, 1)
	}
	var recurrenceID time.Time
	if p := comp.Props.Get(ical.PropRecurrenceID); p != nil {
		if recurrenceID, _, err = z.time(p); err != nil {
			return nil, time.Time{}, err
		}
		return ev, recurrenceID, nil
	}
	if rule := comp.Props.Get(ical.PropRecurrenceRule); rule != nil {
		if ev.rules, err = z.rules(comp, rule.Value, ev.Start); err != nil {
			return nil, time.Time{}, fmt.Errorf("calendar: event %q: %w", ev.UID, err)
		}
		ev.Recurs = true
	}
	return ev, time.Time{}, nil
}

var untilRE = regexp.MustCompile(`(?i)UNTIL=(\d{8})(T\d{6}Z?)?`)

// rules makes the set of the times a series happens.
func (z zones) rules(comp *ical.Component, rule string, start time.Time) (*rrule.Set, error) {
	opt, err := rrule.StrToROption(rule)
	if err != nil {
		return nil, err
	}
	// rrule reads an UNTIL without Z as UTC. A date ends the series after
	// that day in the start's zone, and a floating time is in the start's
	// zone too.
	if m := untilRE.FindStringSubmatch(rule); m != nil && !strings.HasSuffix(strings.ToUpper(m[2]), "Z") {
		if m[2] == "" {
			if d, err := time.ParseInLocation("20060102", m[1], start.Location()); err == nil {
				opt.Until = d.AddDate(0, 0, 1).Add(-time.Second)
			}
		} else if t, err := time.ParseInLocation("20060102T150405", m[1]+m[2], start.Location()); err == nil {
			opt.Until = t
		}
	}
	opt.Dtstart = start
	r, err := rrule.NewRRule(*opt)
	if err != nil {
		return nil, err
	}
	set := &rrule.Set{}
	set.RRule(r)
	for _, name := range []string{ical.PropExceptionDates, ical.PropRecurrenceDates} {
		for i := range comp.Props[name] {
			ts, date, err := z.times(&comp.Props[name][i])
			if err != nil {
				return nil, err
			}
			for _, t := range ts {
				if date && !start.IsZero() {
					// A date names the occurrence of that day.
					t = time.Date(t.Year(), t.Month(), t.Day(), start.Hour(), start.Minute(), start.Second(), 0, start.Location())
				}
				if name == ical.PropExceptionDates {
					set.ExDate(t)
				} else {
					set.RDate(t)
				}
			}
		}
	}
	return set, nil
}

// parseOffset reads a UTC offset as "+0800" or "-053000", in seconds.
func parseOffset(s string) (int, bool) {
	if len(s) != 5 && len(s) != 7 || (s[0] != '+' && s[0] != '-') {
		return 0, false
	}
	n := 0
	for i, unit := range []int{3600, 60, 1} {
		if 1+2*i >= len(s) {
			break
		}
		v, err := strconv.Atoi(s[1+2*i : 3+2*i])
		if err != nil {
			return 0, false
		}
		n += v * unit
	}
	if s[0] == '-' {
		n = -n
	}
	return n, true
}
