package cli

import (
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Bush2021/fumi/internal/caldav"
	"github.com/Bush2021/fumi/internal/calendar"
	"github.com/Bush2021/fumi/internal/config"
)

type eventsOut struct {
	Events []eventOut `json:"events"`
	// Notes name the calendars that are not there, and why.
	Notes []string `json:"notes,omitempty"`
}

type eventOut struct {
	Summary string `json:"summary"`
	// Start and End are times, or the first and the last day of an all-day
	// event.
	Start       string `json:"start"`
	End         string `json:"end"`
	AllDay      bool   `json:"all_day,omitempty"`
	Location    string `json:"location,omitempty"`
	Organizer   string `json:"organizer,omitempty"`
	Description string `json:"description,omitempty"`
	Recurring   bool   `json:"recurring,omitempty"`
	Calendar    string `json:"calendar"`
	// Account is the calendar's account; a subscribed calendar has none.
	Account string `json:"account,omitempty"`

	start, end time.Time
	shown      string // the calendar, with its account when several have calendars
}

type eventsIn struct {
	account, since, until string
}

func eventsFlags(fs *flag.FlagSet) func(*env, []string) error {
	var in eventsIn
	fs.StringVar(&in.account, "account", "", "only the calendars of the account with this `address` or ID, none subscribed to")
	fs.StringVar(&in.since, "since", "", "from this `day`, YYYY-MM-DD, or time in RFC 3339 (default: today)")
	fs.StringVar(&in.until, "until", "", "up to this `day`, included, or before this time (default: 6 days after -since)")
	return func(e *env, args []string) error {
		if len(args) > 0 {
			return usagef("events takes no arguments: -since and -until give the days")
		}
		out, err := e.events(in)
		if err != nil {
			return err
		}
		if e.json {
			return e.writeJSON(out)
		}
		heading := ""
		for _, ev := range out.Events {
			if d := ev.start.Local().Format("Mon 2006-01-02"); d != heading {
				heading = d
				fmt.Fprintln(e.out, d)
			}
			what := ev.Summary
			if ev.Location != "" {
				what += " @ " + ev.Location
			}
			fmt.Fprintf(e.out, "  %s  %s%s\n", span(ev.start, ev.end, ev.AllDay), what, aside(ev.shown))
		}
		for _, n := range out.Notes {
			e.note("%s", n)
		}
		if len(out.Events) == 0 {
			e.note("no events")
		}
		return nil
	}
}

func (e *env) events(in eventsIn) (eventsOut, error) {
	out := eventsOut{Events: []eventOut{}}
	from, err := day("since", in.since, false)
	if err != nil {
		return out, err
	}
	if from.IsZero() {
		y, m, d := time.Now().Date()
		from = time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	}
	to, err := day("until", in.until, true)
	if err != nil {
		return out, err
	}
	if to.IsZero() {
		to = from.AddDate(0, 0, 7)
	}
	if !to.After(from) {
		return out, usagef("-until is before -since")
	}
	list, err := e.profile.accounts()
	if err != nil {
		return out, err
	}
	accs, err := pick(list, in.account)
	if err != nil {
		return out, err
	}
	settings, err := e.settings()
	if err != nil {
		return out, err
	}
	hidden := settings.HiddenCalendars
	add := func(events []*calendar.Event, cal, account, shown string) {
		for _, ev := range events {
			for _, o := range ev.Between(from, to) {
				x := eventOut{Summary: o.Summary, AllDay: o.AllDay, Location: o.Location, Organizer: o.Organizer,
					Description: tidy(o.Description), Recurring: o.Recurs, Calendar: cal, Account: account,
					start: o.Start, end: o.End, shown: shown}
				x.Start, x.End = spanJSON(o.Start, o.End, o.AllDay)
				out.Events = append(out.Events, x)
			}
		}
	}
	// Every account's, to name the account beside the calendar when
	// several have calendars, as Fumi does.
	type loaded struct {
		cals []caldav.Calendar
		err  error
	}
	all := map[string]loaded{}
	several := 0
	for _, a := range list {
		if a.Kind == config.KindGraph {
			continue
		}
		cals, err := e.calendars(a.ID)
		all[a.ID] = loaded{cals, err}
		if err == nil && len(cals) > 0 {
			several++
		}
	}
	for _, a := range accs {
		if a.Kind == config.KindGraph {
			out.Notes = append(out.Notes, a.Label()+": Fumi does not sync the calendars of Microsoft accounts")
			continue
		}
		cals, err := all[a.ID].cals, all[a.ID].err
		if err != nil {
			out.Notes = append(out.Notes, a.Label()+": its calendars cannot be read: "+err.Error())
			continue
		}
		if len(cals) == 0 {
			out.Notes = append(out.Notes, a.Label()+": Fumi has synced no calendars of it")
		}
		var left []string
		for _, c := range cals {
			if slices.Contains(hidden, hiddenKey(a.ID, c.Path)) {
				left = append(left, c.Name)
				continue
			}
			shown := c.Name
			if several > 1 {
				shown += ", " + a.Label()
			}
			add(c.Events, c.Name, a.Label(), shown)
		}
		if len(left) > 0 {
			out.Notes = append(out.Notes, a.Label()+": left out the calendars hidden in Fumi: "+strings.Join(left, ", "))
		}
	}
	// The calendars subscribed to are of no account, and named alone, as
	// on the 日历 page.
	if in.account == "" {
		var left []string
		for _, s := range e.subscribed(settings) {
			switch {
			case s.hidden:
				left = append(left, s.name)
				continue
			case s.err != nil:
				out.Notes = append(out.Notes, s.name+": the subscribed calendar cannot be read: "+s.err.Error())
				continue
			case s.snap == nil:
				out.Notes = append(out.Notes, s.name+": Fumi has not read the subscribed calendar yet")
				continue
			}
			feed, err := s.snap.Parse()
			if err != nil {
				out.Notes = append(out.Notes, s.name+": some of the subscribed calendar cannot be read: "+err.Error())
			}
			add(feed.Events, s.name, "", s.name)
		}
		if len(left) > 0 {
			out.Notes = append(out.Notes, "left out the subscribed calendars hidden in Fumi: "+strings.Join(left, ", "))
		}
	}
	slices.SortStableFunc(out.Events, func(x, y eventOut) int {
		if c := x.start.Compare(y.start); c != 0 {
			return c
		}
		return y.end.Compare(x.end)
	})
	return out, nil
}

// spanJSON writes when something happens for JSON: times, or for a whole
// day the first and the last day.
func spanJSON(start, end time.Time, allDay bool) (string, string) {
	if !allDay {
		return stamp(start), stamp(end)
	}
	return start.Format(time.DateOnly), lastDay(start, end).Format(time.DateOnly)
}

// lastDay is the last day of an all-day event, whose end is the midnight
// after it.
func lastDay(start, end time.Time) time.Time {
	last := end.AddDate(0, 0, -1)
	if last.Before(start) {
		return start
	}
	return last
}

// span writes when something happens for people, in the local time.
func span(start, end time.Time, allDay bool) string {
	if allDay {
		if last := lastDay(start, end); !sameDay(last, start) {
			return "all day to " + last.Format("Mon 2006-01-02")
		}
		return "all day"
	}
	start, end = start.Local(), end.Local()
	switch {
	case !end.After(start):
		return start.Format("15:04")
	case sameDay(start, end):
		return start.Format("15:04") + "-" + end.Format("15:04")
	}
	return start.Format("15:04") + " to " + end.Format("Mon 2006-01-02 15:04")
}

func sameDay(a, b time.Time) bool {
	y1, m1, d1 := a.Date()
	y2, m2, d2 := b.Date()
	return y1 == y2 && m1 == m2 && d1 == d2
}
