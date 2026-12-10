package invite

import (
	"strings"
	"testing"
	"time"
)

// outlook is an invitation as Outlook sends it: Windows zone names.
const outlook = "BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nPRODID:Microsoft Exchange Server 2010\r\nVERSION:2.0\r\n" +
	"BEGIN:VTIMEZONE\r\nTZID:China Standard Time\r\nBEGIN:STANDARD\r\nDTSTART:16010101T000000\r\nTZOFFSETFROM:+0800\r\nTZOFFSETTO:+0800\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n" +
	"BEGIN:VEVENT\r\nORGANIZER;CN=Mio:mailto:mio@work.example\r\n" +
	"ATTENDEE;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE;CN=Aki:mailto:Me@Example.org\r\n" +
	"ATTENDEE;ROLE=REQ-PARTICIPANT;PARTSTAT=ACCEPTED;CN=Lin:mailto:lin@example.com\r\n" +
	"SUMMARY;LANGUAGE=zh-CN:设计评审\r\nDTSTART;TZID=China Standard Time:20261120T140000\r\nDTEND;TZID=China Standard Time:20261120T150000\r\n" +
	"UID:040000008200E00074C5B7101A82E008\r\nSEQUENCE:2\r\nDTSTAMP:20261117T080000Z\r\nLOCATION:3 楼会议室\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

// custom is one with a zone Outlook named itself.
const custom = "BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nVERSION:2.0\r\n" +
	"BEGIN:VTIMEZONE\r\nTZID:Customized Time Zone\r\nBEGIN:STANDARD\r\nDTSTART:16010101T000000\r\nTZOFFSETFROM:+0900\r\nTZOFFSETTO:+0900\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n" +
	"BEGIN:VEVENT\r\nUID:c1\r\nDTSTAMP:20261117T080000Z\r\nSUMMARY:Sync\r\nDTSTART;TZID=Customized Time Zone:20261120T100000\r\nDTEND;TZID=Customized Time Zone:20261120T103000\r\nRRULE:FREQ=WEEKLY\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

const allDay = "BEGIN:VCALENDAR\r\nMETHOD:CANCEL\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:d1\r\nDTSTAMP:20261117T080000Z\r\nSUMMARY:Offsite\r\n" +
	"DTSTART;VALUE=DATE:20261201\r\nDTEND;VALUE=DATE:20261203\r\nSTATUS:CANCELLED\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

func TestParse(t *testing.T) {
	inv, err := Parse(outlook)
	if err != nil {
		t.Fatal(err)
	}
	shanghai := time.FixedZone("", 8*3600)
	if inv.Method != Request || inv.Summary != "设计评审" || inv.Location != "3 楼会议室" || inv.Sequence != 2 ||
		!inv.Start.Equal(time.Date(2026, 11, 20, 14, 0, 0, 0, shanghai)) || inv.End.Sub(inv.Start) != time.Hour {
		t.Errorf("%+v", inv)
	}
	if inv.Organizer.Addr != "mio@work.example" || inv.Organizer.Name != "Mio" || len(inv.Attendees) != 2 {
		t.Errorf("people %+v %+v", inv.Organizer, inv.Attendees)
	}
	if me, ok := inv.Attendee("me@example.org"); !ok || me.Status != NeedsAction {
		t.Errorf("me %+v %v", me, ok)
	}

	c, err := Parse(custom)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Start.Equal(time.Date(2026, 11, 20, 1, 0, 0, 0, time.UTC)) || !c.Recurs {
		t.Errorf("custom zone: %v %v", c.Start, c.Recurs)
	}

	d, err := Parse(allDay)
	if err != nil {
		t.Fatal(err)
	}
	if !d.AllDay || !d.Cancelled || d.Start.Day() != 1 || d.End.Day() != 3 {
		t.Errorf("all day: %+v", d)
	}
}

func TestReply(t *testing.T) {
	inv, _ := Parse(outlook)
	out, err := inv.Reply(Person{Name: "Aki", Addr: "me@example.org"}, Accepted, time.Date(2026, 11, 18, 1, 2, 3, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"METHOD:REPLY", "UID:040000008200E00074C5B7101A82E008", "SEQUENCE:2", "DTSTAMP:20261118T010203Z",
		"DTSTART;TZID=China Standard Time:20261120T140000", "ORGANIZER;CN=Mio:mailto:mio@work.example", "TZID:China Standard Time",
		"PARTSTAT=ACCEPTED", "mailto:me@example.org", "\r\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if _, err := inv.Reply(Person{Name: `Aki "K"`, Addr: "me@example.org"}, Declined, time.Now()); err != nil {
		t.Errorf("a name with quotes: %v", err)
	}
	if strings.Contains(out, "lin@example.com") {
		t.Errorf("another attendee in the reply:\n%s", out)
	}
	back, err := Parse(out)
	if err != nil || back.Method != Reply || len(back.Attendees) != 1 || back.Attendees[0].Status != Accepted {
		t.Errorf("reply read back: %+v %v", back, err)
	}
}

// An invitation to one occurrence names it, so that each is answered apart.
func TestRecurrenceID(t *testing.T) {
	one := strings.Replace(outlook, "SEQUENCE:2\r\n", "SEQUENCE:2\r\nRECURRENCE-ID:20261127T060000Z\r\n", 1)
	inv, err := Parse(one)
	if err != nil {
		t.Fatal(err)
	}
	if inv.RecurrenceID != "20261127T060000Z" {
		t.Errorf("RECURRENCE-ID %q", inv.RecurrenceID)
	}
	if all, _ := Parse(outlook); all.RecurrenceID != "" {
		t.Errorf("the whole event names %q", all.RecurrenceID)
	}
}
