// Package invite reads the invitations mail carries (iCalendar, RFC 5545,
// sent as iTIP, RFC 5546) and writes the replies to them.
package invite

import (
	"errors"
	"strconv"
	"strings"
	"time"

	ics "github.com/arran4/golang-ical"
)

// Methods of iTIP messages.
const (
	Request = "REQUEST"
	Cancel  = "CANCEL"
	Reply   = "REPLY"
	Publish = "PUBLISH"
)

// Answers to an invitation, as PARTSTAT says them.
const (
	Accepted    = string(ics.ParticipationStatusAccepted)
	Tentative   = string(ics.ParticipationStatusTentative)
	Declined    = string(ics.ParticipationStatusDeclined)
	NeedsAction = string(ics.ParticipationStatusNeedsAction)
)

// Person is an event's organizer or one of its attendees.
type Person struct {
	Name, Addr string
	Status     string // the attendee's answer, PARTSTAT
}

// Invite is the event of an iTIP message.
type Invite struct {
	Method    string
	UID       string
	Sequence  int
	Summary   string
	Location  string
	Start     time.Time
	End       time.Time // zero when the event gives none
	AllDay    bool      // Start and End are dates, End the day after the last
	Recurs    bool
	Cancelled bool
	Organizer Person
	Attendees []Person

	cal   *ics.Calendar
	event *ics.VEvent
}

// ErrNoEvent is a calendar without an event.
var ErrNoEvent = errors.New("invite: no event")

// Parse reads an iCalendar object.
func Parse(data string) (*Invite, error) {
	zones := map[string]*time.Location{}
	cal, err := ics.ParseCalendarWithOptions(strings.NewReader(data), ics.WithTimezoneMapper(func(tzid string) *time.Location {
		if loc := ics.WindowsTimezoneToIANA(tzid); loc != nil {
			return loc
		}
		if _, err := time.LoadLocation(tzid); err == nil {
			return nil
		}
		// A name Outlook made up, as "Customized Time Zone": the offset its
		// VTIMEZONE gives standard time.
		return zones[tzid]
	}))
	if err != nil {
		return nil, err
	}
	for _, c := range cal.Components {
		if tz, ok := c.(*ics.VTimezone); ok {
			if id := tz.GetProperty(ics.ComponentPropertyTzid); id != nil {
				zones[id.Value] = standardOffset(tz, id.Value)
			}
		}
	}
	events := cal.Events()
	if len(events) == 0 {
		return nil, ErrNoEvent
	}
	ev := events[0]
	inv := &Invite{cal: cal, event: ev, Method: strings.ToUpper(calendarProp(cal, ics.PropertyMethod))}
	get := func(p ics.ComponentProperty) string {
		if v := ev.GetProperty(p); v != nil {
			return v.Value
		}
		return ""
	}
	inv.UID = get(ics.ComponentPropertyUniqueId)
	inv.Sequence, _ = strconv.Atoi(get(ics.ComponentPropertySequence))
	inv.Summary = get(ics.ComponentPropertySummary)
	inv.Location = get(ics.ComponentPropertyLocation)
	inv.Recurs = get(ics.ComponentPropertyRrule) != ""
	inv.Cancelled = inv.Method == Cancel || strings.EqualFold(get(ics.ComponentPropertyStatus), "CANCELLED")
	if p := ev.GetProperty(ics.ComponentPropertyDtStart); p != nil {
		inv.AllDay = len(p.Value) == 8 || strings.EqualFold(first(p.ICalParameters["VALUE"]), "DATE")
	}
	if inv.AllDay {
		inv.Start, err = ev.GetAllDayStartAt()
		if err == nil {
			inv.End, _ = ev.GetAllDayEndAt()
		}
	} else {
		inv.Start, err = ev.GetStartAt()
		if err == nil {
			inv.End, _ = ev.GetEndAt()
		}
	}
	if err != nil {
		return nil, err
	}
	if inv.End.IsZero() && inv.AllDay {
		inv.End = inv.Start.AddDate(0, 0, 1)
	}
	if o := ev.GetProperty(ics.ComponentPropertyOrganizer); o != nil {
		inv.Organizer = Person{Name: first(o.ICalParameters[string(ics.ParameterCn)]), Addr: mailto(o.Value)}
	}
	for _, a := range ev.Attendees() {
		inv.Attendees = append(inv.Attendees, Person{Name: first(a.ICalParameters[string(ics.ParameterCn)]),
			Addr: mailto(a.Value), Status: strings.ToUpper(string(a.ParticipationStatus()))})
	}
	return inv, nil
}

// Attendee returns the attendee of an address, false when it is none.
func (inv *Invite) Attendee(addr string) (Person, bool) {
	for _, a := range inv.Attendees {
		if strings.EqualFold(a.Addr, addr) {
			return a, true
		}
	}
	return Person{}, false
}

// Reply writes the iTIP REPLY of me to the invitation: the event as the
// organizer knows it, with me alone among its attendees, answering
// status.
func (inv *Invite) Reply(me Person, status string, now time.Time) string {
	cal := ics.NewCalendarFor("Fumi")
	cal.SetMethod(ics.MethodReply)
	// The times of the event are in the zones the invitation defined.
	for _, c := range inv.cal.Components {
		if tz, ok := c.(*ics.VTimezone); ok {
			cal.Components = append(cal.Components, tz)
		}
	}
	ev := cal.AddEvent(inv.UID)
	for _, p := range []ics.ComponentProperty{ics.ComponentPropertyDtStart, ics.ComponentPropertyDtEnd, ics.ComponentPropertyRecurrenceId,
		ics.ComponentPropertyOrganizer, ics.ComponentPropertySummary, ics.ComponentPropertyLocation} {
		if v := inv.event.GetProperty(p); v != nil {
			ev.Properties = append(ev.Properties, *v)
		}
	}
	ev.SetSequence(inv.Sequence)
	ev.SetDtStampTime(now)
	params := []ics.PropertyParameter{&ics.KeyValues{Key: string(ics.ParameterParticipationStatus), Value: []string{status}}}
	if me.Name != "" {
		params = append(params, ics.WithCN(me.Name))
	}
	ev.AddAttendee("mailto:"+me.Addr, params...)
	return cal.Serialize(ics.WithNewLineWindows)
}

// standardOffset is the zone of a VTIMEZONE's standard time, without its
// daylight saving time.
func standardOffset(tz *ics.VTimezone, name string) *time.Location {
	for _, c := range tz.Components {
		if s, ok := c.(*ics.Standard); ok {
			if p := s.GetProperty(ics.ComponentProperty(ics.PropertyTzoffsetto)); p != nil {
				if off, ok := parseOffset(p.Value); ok {
					return time.FixedZone(name, off)
				}
			}
		}
	}
	return nil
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

func calendarProp(cal *ics.Calendar, p ics.Property) string {
	for _, cp := range cal.CalendarProperties {
		if cp.IANAToken == string(p) {
			return cp.Value
		}
	}
	return ""
}

func mailto(v string) string {
	if len(v) > 7 && strings.EqualFold(v[:7], "mailto:") {
		return strings.ToLower(v[7:])
	}
	return strings.ToLower(v)
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}
