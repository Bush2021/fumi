// Package invite reads the invitations mail carries (iCalendar, RFC 5545,
// sent as iTIP, RFC 5546) and writes the replies to them.
package invite

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"github.com/Bush2021/fumi/internal/calendar"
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
	Accepted    = "ACCEPTED"
	Tentative   = "TENTATIVE"
	Declined    = "DECLINED"
	NeedsAction = "NEEDS-ACTION"
)

// Person is an event's organizer or one of its attendees.
type Person struct {
	Name, Addr string
	Status     string // the attendee's answer, PARTSTAT
}

// Invite is the event of an iTIP message.
type Invite struct {
	Method   string
	UID      string
	Sequence int
	Summary  string
	Location string
	Start    time.Time
	End      time.Time // Start when the event gives no end
	AllDay   bool      // Start and End are dates, End the day after the last
	Recurs   bool
	// RecurrenceID names the one occurrence of a recurring event the
	// invitation is about, "" for the whole event.
	RecurrenceID string
	Cancelled    bool
	Organizer    Person
	Attendees    []Person

	cal   *ical.Calendar
	event *ical.Component
}

// ErrNoEvent is a calendar without an event.
var ErrNoEvent = errors.New("invite: no event")

// Parse reads an iCalendar object.
func Parse(data string) (*Invite, error) {
	cal, err := ical.NewDecoder(strings.NewReader(data)).Decode()
	if err != nil {
		return nil, err
	}
	var comp *ical.Component
	for _, c := range cal.Children {
		if c.Name == ical.CompEvent {
			comp = c
			break
		}
	}
	if comp == nil {
		return nil, ErrNoEvent
	}
	ev, err := calendar.ParseEvent(cal, comp)
	if err != nil {
		return nil, err
	}
	method, _ := cal.Props.Text(ical.PropMethod)
	inv := &Invite{Method: strings.ToUpper(method), UID: ev.UID, Summary: ev.Summary, Location: ev.Location,
		Start: ev.Start, End: ev.End, AllDay: ev.AllDay, Recurs: comp.Props.Get(ical.PropRecurrenceRule) != nil,
		cal: cal, event: comp}
	inv.Cancelled = inv.Method == Cancel || ev.Cancelled
	if p := comp.Props.Get(ical.PropRecurrenceID); p != nil {
		inv.RecurrenceID = p.Value
	}
	if p := comp.Props.Get(ical.PropSequence); p != nil {
		inv.Sequence, _ = strconv.Atoi(p.Value)
	}
	if o := comp.Props.Get(ical.PropOrganizer); o != nil {
		inv.Organizer = Person{Name: o.Params.Get(ical.ParamCommonName), Addr: mailto(o.Value)}
	}
	for _, a := range comp.Props.Values(ical.PropAttendee) {
		inv.Attendees = append(inv.Attendees, Person{Name: a.Params.Get(ical.ParamCommonName), Addr: mailto(a.Value),
			Status: strings.ToUpper(a.Params.Get(ical.ParamParticipationStatus))})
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

// paramSafe keeps out of a parameter what iCalendar cannot carry in one.
var paramSafe = strings.NewReplacer("\"", "'", "\r", " ", "\n", " ")

// Reply writes the iTIP REPLY of me to the invitation: the event as the
// organizer knows it, with me alone among its attendees, answering
// status.
func (inv *Invite) Reply(me Person, status string, now time.Time) (string, error) {
	cal := ical.NewCalendar()
	cal.Props.SetText(ical.PropVersion, "2.0")
	cal.Props.SetText(ical.PropProductID, "-//Fumi//Fumi//EN")
	cal.Props.SetText(ical.PropMethod, Reply)
	// The times of the event are in the zones the invitation defined.
	for _, c := range inv.cal.Children {
		if c.Name == ical.CompTimezone {
			cal.Children = append(cal.Children, c)
		}
	}
	ev := ical.NewComponent(ical.CompEvent)
	for _, name := range []string{ical.PropUID, ical.PropDateTimeStart, ical.PropDateTimeEnd, ical.PropRecurrenceID,
		ical.PropOrganizer, ical.PropSummary, ical.PropLocation} {
		if p := inv.event.Props.Get(name); p != nil {
			ev.Props.Set(p)
		}
	}
	seq := ical.NewProp(ical.PropSequence)
	seq.Value = strconv.Itoa(inv.Sequence)
	ev.Props.Set(seq)
	ev.Props.SetDateTime(ical.PropDateTimeStamp, now.UTC())
	att := ical.NewProp(ical.PropAttendee)
	att.Value = "mailto:" + paramSafe.Replace(me.Addr)
	att.Params.Set(ical.ParamParticipationStatus, status)
	if me.Name != "" {
		att.Params.Set(ical.ParamCommonName, paramSafe.Replace(me.Name))
	}
	ev.Props.Set(att)
	cal.Children = append(cal.Children, ev)
	var b strings.Builder
	if err := ical.NewEncoder(&b).Encode(cal); err != nil {
		return "", err
	}
	return b.String(), nil
}

func mailto(v string) string {
	if len(v) > 7 && strings.EqualFold(v[:7], "mailto:") {
		return strings.ToLower(v[7:])
	}
	return strings.ToLower(v)
}
