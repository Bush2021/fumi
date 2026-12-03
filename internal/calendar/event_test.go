package calendar

import (
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"
)

func parse(t *testing.T, body string) []*Event {
	t.Helper()
	cal, err := ical.NewDecoder(strings.NewReader("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:test\r\n" + body + "END:VCALENDAR\r\n")).Decode()
	if err != nil {
		t.Fatal(err)
	}
	evs, err := Parse(cal)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func starts(occ []Occurrence) []string {
	var out []string
	for _, o := range occ {
		out = append(out, o.Start.UTC().Format("01-02 15:04"))
	}
	return out
}

func TestOnce(t *testing.T) {
	evs := parse(t, "BEGIN:VEVENT\r\nUID:a\r\nDTSTAMP:20261101T000000Z\r\nSUMMARY:评审\r\nLOCATION:3 楼\r\n"+
		"ORGANIZER;CN=林晓:mailto:lin@example.com\r\nDTSTART;TZID=Asia/Shanghai:20261120T140000\r\nDTEND;TZID=Asia/Shanghai:20261120T150000\r\nEND:VEVENT\r\n")
	if len(evs) != 1 {
		t.Fatalf("%d events", len(evs))
	}
	e := evs[0]
	if e.Summary != "评审" || e.Location != "3 楼" || e.Organizer != "林晓" || e.Recurs || e.AllDay {
		t.Errorf("%+v", e)
	}
	if got := e.Start.UTC().Format(time.RFC3339); got != "2026-11-20T06:00:00Z" {
		t.Errorf("start %s", got)
	}
	day := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	if n := len(e.Between(day, day.AddDate(0, 0, 1))); n != 1 {
		t.Errorf("%d occurrences that day", n)
	}
	if n := len(e.Between(day.Add(7*time.Hour), day.AddDate(0, 0, 1))); n != 0 {
		t.Errorf("%d occurrences after it ended", n)
	}
}

func TestAllDay(t *testing.T) {
	evs := parse(t, "BEGIN:VEVENT\r\nUID:d\r\nDTSTAMP:20261101T000000Z\r\nSUMMARY:Offsite\r\n"+
		"DTSTART;VALUE=DATE:20261201\r\nDTEND;VALUE=DATE:20261203\r\nEND:VEVENT\r\n")
	e := evs[0]
	if !e.AllDay || e.Start != time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local) || e.End != time.Date(2026, 12, 3, 0, 0, 0, 0, time.Local) {
		t.Errorf("%v %v %v", e.AllDay, e.Start, e.End)
	}
}

// A date without DTEND, as Canvas writes a day's event, or with one equal
// to DTSTART, is that one day.
func TestAllDayOneDay(t *testing.T) {
	evs := parse(t, "BEGIN:VEVENT\r\nUID:e\r\nDTSTAMP:20261101T000000Z\r\nDTSTART;VALUE=DATE:20261204\r\nEND:VEVENT\r\n"+
		"BEGIN:VEVENT\r\nUID:f\r\nDTSTAMP:20261101T000000Z\r\nDTSTART;VALUE=DATE:20261204\r\nDTEND;VALUE=DATE:20261204\r\nEND:VEVENT\r\n")
	for _, e := range evs {
		if !e.AllDay || e.End != time.Date(2026, 12, 5, 0, 0, 0, 0, time.Local) {
			t.Errorf("%s: %v %v %v", e.UID, e.AllDay, e.Start, e.End)
		}
	}
}

func TestWeekly(t *testing.T) {
	// Every Friday at 10:00 New York time from 2026-10-30, five times, the
	// third moved an hour later, the fourth taken out. Daylight saving time
	// ends on 2026-11-01, so the UTC hour moves.
	evs := parse(t, "BEGIN:VEVENT\r\nUID:w\r\nDTSTAMP:20261101T000000Z\r\nSUMMARY:Sync\r\n"+
		"DTSTART;TZID=America/New_York:20261030T100000\r\nDTEND;TZID=America/New_York:20261030T103000\r\n"+
		"RRULE:FREQ=WEEKLY;COUNT=5\r\nEXDATE;TZID=America/New_York:20261120T100000\r\nEND:VEVENT\r\n"+
		"BEGIN:VEVENT\r\nUID:w\r\nDTSTAMP:20261101T000000Z\r\nSUMMARY:Sync (later)\r\nRECURRENCE-ID;TZID=America/New_York:20261113T100000\r\n"+
		"DTSTART;TZID=America/New_York:20261113T110000\r\nDTEND;TZID=America/New_York:20261113T113000\r\nEND:VEVENT\r\n")
	if len(evs) != 1 || !evs[0].Recurs {
		t.Fatalf("%d events", len(evs))
	}
	occ := evs[0].Between(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	want := []string{"10-30 14:00", "11-06 15:00", "11-13 16:00", "11-27 15:00"}
	if got := starts(occ); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("starts %v, want %v", got, want)
	}
	if occ[2].Summary != "Sync (later)" || occ[2].End.Sub(occ[2].Start) != 30*time.Minute {
		t.Errorf("moved %+v", occ[2])
	}
	// One that started before the range and ends in it is in it.
	in := evs[0].Between(time.Date(2026, 10, 30, 14, 15, 0, 0, time.UTC), time.Date(2026, 10, 30, 14, 20, 0, 0, time.UTC))
	if len(in) != 1 {
		t.Errorf("%d occurrences over the range", len(in))
	}
}

func TestUntilDate(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	time.Local, ny = ny, time.Local
	defer func() { time.Local = ny }()
	evs := parse(t, "BEGIN:VEVENT\r\nUID:u\r\nDTSTAMP:20261101T000000Z\r\nSUMMARY:Standup\r\n"+
		"DTSTART;VALUE=DATE:20261228\r\nRRULE:FREQ=DAILY;UNTIL=20261231\r\nEND:VEVENT\r\n")
	occ := evs[0].Between(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC))
	if len(occ) != 4 {
		t.Errorf("%d days, want 4 (the 28th to the 31st)", len(occ))
	}
}

func TestWindowsZone(t *testing.T) {
	evs := parse(t, "BEGIN:VTIMEZONE\r\nTZID:Customized Time Zone\r\nBEGIN:STANDARD\r\nDTSTART:16010101T000000\r\nTZOFFSETFROM:+0800\r\nTZOFFSETTO:+0800\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n"+
		"BEGIN:VEVENT\r\nUID:x\r\nDTSTAMP:20261101T000000Z\r\nDTSTART;TZID=China Standard Time:20261120T100000\r\nDTEND;TZID=Customized Time Zone:20261120T110000\r\nEND:VEVENT\r\n")
	if s, e := evs[0].Start.UTC().Hour(), evs[0].End.UTC().Hour(); s != 2 || e != 3 {
		t.Errorf("UTC hours %d to %d, want 2 to 3", s, e)
	}
}

func TestCancelled(t *testing.T) {
	evs := parse(t, "BEGIN:VEVENT\r\nUID:c\r\nDTSTAMP:20261101T000000Z\r\nDTSTART:20261120T100000Z\r\nRRULE:FREQ=DAILY;COUNT=3\r\nEND:VEVENT\r\n"+
		"BEGIN:VEVENT\r\nUID:c\r\nDTSTAMP:20261101T000000Z\r\nRECURRENCE-ID:20261121T100000Z\r\nDTSTART:20261121T100000Z\r\nSTATUS:CANCELLED\r\nEND:VEVENT\r\n")
	occ := evs[0].Between(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if got := strings.Join(starts(occ), ","); got != "11-20 10:00,11-22 10:00" {
		t.Errorf("starts %s", got)
	}
}
