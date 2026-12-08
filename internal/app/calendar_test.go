package app

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/emersion/go-ical"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/caldav"
	"github.com/Bush2021/fumi/internal/calendar"
)

func events(t *testing.T, body string) []*calendar.Event {
	t.Helper()
	cal, err := ical.NewDecoder(strings.NewReader("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:test\r\n" + body + "END:VCALENDAR\r\n")).Decode()
	if err != nil {
		t.Fatal(err)
	}
	evs, err := calendar.Parse(cal)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func vevent(uid, summary, start, end string, more ...string) string {
	return "BEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20261101T000000Z\r\nSUMMARY:" + summary + "\r\nDTSTART" + start + "\r\nDTEND" + end + "\r\n" +
		strings.Join(more, "") + "END:VEVENT\r\n"
}

// calendarHarness is the app on the 日历 page, on the week of 2026-11-23,
// with two calendars of the account.
func calendarHarness(t *testing.T, dark bool) *harness {
	h := newHarness(t, dark)
	h.tt.SetLocale("zh-Hans")
	h.tt.SetRegion(i18n.RegionFor("zh-CN"))
	work := events(t, vevent("review", "设计评审", ":20261125T140000", ":20261125T150000",
		"LOCATION:3 楼会议室\r\n", "ORGANIZER;CN=林晓:mailto:lin@example.com\r\n", "DESCRIPTION:看一下日历页的设计稿。\\n会议链接在邀请里。\r\n")+
		vevent("one", "1:1", ":20261125T143000", ":20261125T150000")+
		vevent("weekly", "周会", ":20261102T100000", ":20261102T110000", "RRULE:FREQ=WEEKLY;BYDAY=MO\r\n")+
		vevent("holiday", "感恩节", ";VALUE=DATE:20261126", ";VALUE=DATE:20261127")+
		vevent("trip", "出差", ";VALUE=DATE:20261127", ";VALUE=DATE:20261130"))
	personal := events(t, vevent("dinner", "晚餐", ":20261127T190000", ":20261127T210000"))
	h.calendars["a"] = &calRunning{cancel: func() {}, status: ui.NewSignal(backend.Status{State: backend.Ready}), cals: ui.NewSignalFunc([]caldav.Calendar{
		{Path: "/cal/work/", Name: "工作", Events: work},
		{Path: "/cal/personal/", Name: "个人", Color: "#10b981", Events: personal},
	}, nil)}
	h.cal.ready().day.Set(time.Date(2026, 11, 25, 0, 0, 0, 0, time.Local))
	h.settle()
	if err := h.tt.Click("日历"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	return h
}

func TestCalendarWeek(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h := calendarHarness(t, dark)
		for _, s := range []string{"2026年11月23日 – 29日", "设计评审", "1:1", "周会", "感恩节", "出差", "晚餐", "工作", "个人"} {
			if !h.tt.HasText(s) {
				t.Fatalf("no %q in %q", s, h.tt.Texts())
			}
		}
		suffix := "-light"
		if dark {
			suffix = "-dark"
		}
		h.shot(t, "calendar-week"+suffix)
		if err := h.tt.Click("设计评审"); err != nil {
			t.Fatal(err)
		}
		h.settle()
		for _, s := range []string{"11月25日周三 14:00 – 15:00", "3 楼会议室", "林晓", "看一下日历页的设计稿。"} {
			if !h.tt.HasText(s) {
				t.Errorf("details lack %q: %q", s, h.tt.Texts())
			}
		}
		h.shot(t, "calendar-details"+suffix)
	}
}

// An event that starts late in the day, as a deadline at 23:59 does,
// shows inside its day.
func TestCalendarLateEvent(t *testing.T) {
	h := calendarHarness(t, false)
	r := h.calendars["a"]
	cals := r.cals.Peek()
	cals[0].Events = append(cals[0].Events, events(t, vevent("due", "截止", ":20261127T235900", ":20261127T235900"))...)
	r.cals.Set(cals)
	h.cal.hours.ScrollTo(0, 24*hourHeight)
	h.settle()
	ev, ok := h.tt.Find("截止")
	end, ok2 := h.tt.Find("23:00")
	midnight := end.Y + end.H/2 + hourHeight
	if !ok || !ok2 || ev.Y+ev.H > midnight+1 || ev.Y < midnight-hourHeight/2 {
		t.Errorf("the event at %+v, 23:00 at %+v", ev, end)
	}
	h.shot(t, "calendar-late-event")
}

// Long titles, as a Canvas feed has every day, stay inside their days:
// the days keep their places, and the calendars beside them theirs.
func TestCalendarLongTitles(t *testing.T) {
	h := calendarHarness(t, false)
	side, _ := h.tt.Find("工作")
	holiday, _ := h.tt.Find("感恩节")
	dinner, _ := h.tt.Find("晚餐")
	r := h.calendars["a"]
	cals := r.cals.Peek()
	for d := 23; d <= 29; d++ {
		day := "202611" + strconv.Itoa(d)
		for i := range 3 {
			uid := day + "-" + strconv.Itoa(i)
			cals[0].Events = append(cals[0].Events, events(t, vevent(uid, "Draft "+strconv.Itoa(i)+" Self Reflection, written in class with the Writing Center", ";VALUE=DATE:"+day, ";VALUE=DATE:"+day))...)
		}
	}
	r.cals.Set(cals)
	h.settle()
	side2, ok := h.tt.Find("工作")
	holiday2, ok2 := h.tt.Find("感恩节")
	dinner2, ok3 := h.tt.Find("晚餐")
	if !ok || !ok2 || !ok3 || side2 != side || holiday2.X != holiday.X || holiday2.W != holiday.W || dinner2.X != dinner.X {
		t.Errorf("工作 at %+v, was %+v; 感恩节 at %+v, was %+v; 晚餐 at %+v, was %+v", side2, side, holiday2, holiday, dinner2, dinner)
	}
	h.shot(t, "calendar-long-titles")
	h.cal.mode.Set(1)
	h.settle()
	if side3, ok := h.tt.Find("工作"); !ok || side3 != side {
		t.Errorf("in the month, 工作 at %+v, was %+v", side3, side)
	}
	h.shot(t, "calendar-long-titles-month")
}

func TestCalendarMonth(t *testing.T) {
	h := calendarHarness(t, false)
	h.cal.mode.Set(1)
	h.settle()
	if !h.tt.HasText("2026年11月") || !h.tt.HasText("晚餐") {
		t.Fatalf("month: %q", h.tt.Texts())
	}
	h.shot(t, "calendar-month")
	if err := h.tt.Click("下个月"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tt.HasText("2026年12月") || h.tt.HasText("设计评审") {
		t.Errorf("next month: %q", h.tt.Texts())
	}
}

func TestCalendarHide(t *testing.T) {
	h := calendarHarness(t, false)
	if err := h.tt.Click("个人"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.tt.HasText("晚餐") || !h.tt.HasText("设计评审") {
		t.Errorf("after hiding 个人: %q", h.tt.Texts())
	}
	if len(h.settings.HiddenCalendars) != 1 || h.settings.HiddenCalendars[0] != "a /cal/personal/" {
		t.Errorf("hidden %q", h.settings.HiddenCalendars)
	}
}

func TestCalendarNoServer(t *testing.T) {
	h := calendarHarness(t, false)
	h.calendars["a"].cals.Set(nil)
	h.calendars["a"].status.Set(backend.Status{State: backend.Failed, Err: caldav.ErrNoServer})
	h.settle()
	if !h.tt.HasText("没有找到这个账户的日历服务器。") || h.tt.HasText("设计评审") {
		t.Errorf("%q", h.tt.Texts())
	}
	h.shot(t, "calendar-no-server")
	if err := h.tt.Click("服务器设置…"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tt.HasText("日历服务器") {
		t.Errorf("the dialog has no 日历服务器: %q", h.tt.Texts())
	}
	h.shot(t, "calendar-servers")
}
