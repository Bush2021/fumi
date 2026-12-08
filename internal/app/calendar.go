package app

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/caldav"
	"github.com/Bush2021/fumi/internal/calendar"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/oauth"
	"github.com/Bush2021/fumi/locales"
)

const navCalendar = "calendar"

// calRunning is the calendar engine of an account or a subscription, as
// it goes.
type calRunning struct {
	engine interface{ Wake() }
	cancel context.CancelFunc
	done   chan struct{} // a subscription's: closed once its engine ended
	status *ui.Signal[backend.Status]
	cals   *ui.Signal[[]caldav.Calendar]
}

func newCalRunning(cancel context.CancelFunc) *calRunning {
	return &calRunning{cancel: cancel, status: ui.NewSignal(backend.Status{}), cals: ui.NewSignalFunc([]caldav.Calendar(nil), nil)}
}

// calendarPage is the state of the Calendar page.
type calendarPage struct {
	mode   *ui.Signal[int]       // 0 the week, 1 the month
	day    *ui.Signal[time.Time] // a day the page shows, at midnight
	chosen *ui.Signal[string]    // the key of the occurrence whose details show
	hours  *ui.ScrollState
	// version changes as calendars start and stop.
	version *ui.Signal[int]
}

// ready makes the page's state the first time it is asked for, the week's
// hours scrolled to the morning.
func (p *calendarPage) ready() *calendarPage {
	if p.day == nil {
		p.mode, p.day, p.chosen, p.version = ui.NewSignal(0), ui.NewSignal(midnight(time.Now())), ui.NewSignal(""), ui.NewSignal(0)
		p.hours = ui.NewScrollState()
		p.toMorning()
	}
	return p
}

// toMorning shows the morning first in the week's hours, its first hour's
// label whole.
func (p *calendarPage) toMorning() { p.hours.ScrollTo(0, 7*hourHeight-12) }

// changed tells the page that calendars started or stopped.
func (p *calendarPage) changed() {
	p.ready().version.Update(func(v int) int { return v + 1 })
}

// showDay shows the week of a day.
func (p *calendarPage) showDay(day time.Time) {
	p.day.Set(day)
	p.mode.Set(0)
	p.toMorning()
}

// shown is an occurrence of an event of a calendar shown.
type shown struct {
	calendar.Occurrence
	key      string
	color    style.Color
	calendar string // the calendar's name, with the account's when there are several
}

// hasCalendars tells whether an account may have calendars: Gmail through
// Google's CalDAV, IMAP through its server's.
func hasCalendars(acc config.Account) bool {
	return acc.Kind == config.KindGmail || acc.Kind == config.KindIMAP
}

// startCalendar starts, or starts again, the calendar engine of an account.
func (a *App) startCalendar(acc config.Account) {
	a.stopCalendar(acc.ID)
	if !hasCalendars(acc) {
		return
	}
	cfg := caldav.Config{Account: acc, HTTP: a.http, Cache: a.calendarCache(acc.ID)}
	if acc.Kind == config.KindGmail {
		cfg.URL = caldav.GoogleURL
		tokens := a.tokens(acc)
		cfg.Auth = func(req *http.Request) error {
			t, err := tokens.Token()
			if err != nil {
				return err
			}
			t.SetAuthHeader(req)
			return nil
		}
	} else {
		cfg.URL = acc.CalDAV
		cfg.Auth = func(req *http.Request) error {
			b, err := a.secrets.Get(acc.SecretKey())
			if err != nil {
				return err
			}
			req.SetBasicAuth(acc.Username, string(b))
			return nil
		}
		id := acc.ID
		cfg.Found = func(url string) { a.post(func() { a.foundCalDAV(id, url) }) }
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := newCalRunning(cancel)
	cfg.Status = func(s backend.Status) { a.post(func() { r.status.Set(s) }) }
	cfg.Changed = func(cals []caldav.Calendar) { a.post(func() { r.cals.Set(cals) }) }
	e := caldav.New(cfg)
	r.engine = e
	a.calendars[acc.ID] = r
	a.cal.changed()
	go e.Run(ctx)
}

func (a *App) stopCalendar(id string) {
	if r, ok := a.calendars[id]; ok {
		r.cancel()
		delete(a.calendars, id)
		a.cal.changed()
	}
}

func (a *App) calendarCache(id string) string {
	return filepath.Join(a.cacheDir, "calendars", id+".json")
}

// forgetCalendars stops an account's calendars and deletes their cache.
func (a *App) forgetCalendars(id string) {
	a.stopCalendar(id)
	os.Remove(a.calendarCache(id))
}

// foundCalDAV keeps where an account's calendars were found, so that the
// next start does not look again.
func (a *App) foundCalDAV(id, url string) {
	for i := range a.accounts.List {
		if a.accounts.List[i].ID == id && a.accounts.List[i].CalDAV == "" {
			a.accounts.List[i].CalDAV = url
			if err := a.accounts.Save(); err != nil {
				a.fail(func() string { return locales.CalendarAccountSaveFailed(err.Error()) })
			}
		}
	}
}

func midnight(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

// span is the days the page shows: the week of p.day, or the six weeks
// around its month.
func (p *calendarPage) span(first time.Weekday) (time.Time, int) {
	day, month := midnight(p.day.Get()), p.mode.Get() == 1
	if month {
		day = time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.Local)
	}
	start := day.AddDate(0, 0, -((int(day.Weekday()) - int(first) + 7) % 7))
	if month {
		return start, 42
	}
	return start, 7
}

func hiddenKey(account, path string) string { return account + " " + path }

// occurrences returns those of the calendars shown from from to to.
func (a *App) occurrences(from, to time.Time) []shown {
	a.cal.version.Get()
	st := a.shownSettings.Get()
	several := len(a.calendars) > 1
	list := []shown{}
	for _, acc := range a.shownAccounts.Get().List {
		r := a.calendars[acc.ID]
		if r == nil {
			continue
		}
		for _, cal := range r.cals.Get() {
			if slices.Contains(st.HiddenCalendars, hiddenKey(acc.ID, cal.Path)) {
				continue
			}
			color := calendarColor(acc, cal)
			name := cal.Name
			if several {
				name += " · " + acc.Label()
			}
			for _, ev := range cal.Events {
				for _, o := range ev.Between(from, to) {
					key := acc.ID + "|" + cal.Path + "|" + o.UID + "|" + strconv.FormatInt(o.Start.Unix(), 10)
					list = append(list, shown{Occurrence: o, key: key, color: color, calendar: name})
				}
			}
		}
	}
	for _, sub := range st.Subscriptions {
		r := a.feeds[sub.ID]
		if r == nil || slices.Contains(st.HiddenCalendars, sub.ID) {
			continue
		}
		color, name := subscriptionColor(sub), a.subscriptionName(sub)
		for _, cal := range r.cals.Get() {
			for _, ev := range cal.Events {
				for _, o := range ev.Between(from, to) {
					key := sub.ID + "|" + o.UID + "|" + strconv.FormatInt(o.Start.Unix(), 10)
					list = append(list, shown{Occurrence: o, key: key, color: color, calendar: name})
				}
			}
		}
	}
	slices.SortStableFunc(list, func(x, y shown) int {
		if c := x.Start.Compare(y.Start); c != 0 {
			return c
		}
		return y.End.Compare(x.End)
	})
	return list
}

// calendarColor is the color the server gives a calendar, or else its
// account's.
func calendarColor(acc config.Account, cal caldav.Calendar) style.Color {
	for _, s := range []string{cal.Color, acc.Color, config.Colors[0]} {
		if hexColor.MatchString(s) {
			return style.Hex(s)
		}
	}
	return style.Color{}
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// allDay tells an occurrence the week shows in the row above the hours.
func (s shown) allDay() bool { return s.AllDay || s.End.Sub(s.Start) >= 24*time.Hour }

// covers tells whether an occurrence happens on the day that starts at day.
func (s shown) covers(day time.Time) bool {
	next := day.AddDate(0, 0, 1)
	if !s.End.After(s.Start) {
		return !s.Start.Before(day) && s.Start.Before(next)
	}
	return s.Start.Before(next) && s.End.After(day)
}

// calView is what the page shows: the week or the month, from its first
// day.
type calView struct {
	mode  int
	start time.Time
	days  int
}

func (a *App) calendarPage() {
	c := ui.Current()
	p := a.cal.ready()
	region := c.Region()
	view := ui.NewMemo(func() calView {
		start, n := p.span(region.Get().FirstWeekday)
		return calView{p.mode.Get(), start, n}
	})
	list := ui.NewMemoFunc(func() []shown {
		v := view.Get()
		return a.occurrences(v.start, v.start.AddDate(0, 0, v.days))
	}, nil)
	// The line of the time moves on every minute.
	now := ui.NewSignal(time.Now())
	var cancel func()
	var tick func()
	tick = func() {
		t := time.Now()
		now.Set(t)
		cancel = c.After(t.Truncate(time.Minute).Add(time.Minute).Sub(t), tick)
	}
	first := now.Peek()
	cancel = c.After(first.Truncate(time.Minute).Add(time.Minute).Sub(first), tick)
	ui.OnCleanup(func() { cancel() })
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		ui.Row().Style(kit.TopPadding(kit.PageSide, 12, kit.PageSide), style.Gap(8), style.Align(style.Center)).DragWindow().Children(func() {
			kit.Title(locales.CalendarTitle())
			ui.Box().Style(style.Width(16))
			kit.Button(locales.CalendarToday()).Key("today").OnClick(func() {
				p.day.Set(midnight(time.Now()))
				p.toMorning()
			})
			ui.DynamicOn(p.mode.Get, func(mode int) {
				prev, next := locales.CalendarPreviousWeek(), locales.CalendarNextWeek()
				if mode == 1 {
					prev, next = locales.CalendarPreviousMonth(), locales.CalendarNextMonth()
				}
				kit.IconButton("prev", iconChevronLeft, prev, "").OnClick(func() { p.move(-1) })
				kit.IconButton("next", iconChevronRight, next, "").OnClick(func() { p.move(1) })
			})
			ui.Text(func() string { return p.title(view.Get().start) }).Style(style.FontSize(16), style.FontWeight(600))
			ui.Spacer()
			kit.Segmented("mode", p.mode, locales.CalendarWeek(), locales.CalendarMonth())
		})
		ui.Row().Style(style.Grow(1), style.Basis(0)).Children(func() {
			a.calendarSide()
			ui.Column().Style(style.Grow(1), style.Basis(0), style.Height(style.Fill), style.Padding(0, kit.PageSide, 12, 0)).Children(func() {
				ui.DynamicOn(view.Get, func(v calView) {
					if v.mode == 1 {
						a.monthView(v.start, list, now)
					} else {
						a.weekView(v.start, list, now)
					}
				})
			})
		})
	})
}

func (p *calendarPage) move(by int) {
	d := midnight(p.day.Peek())
	if p.mode.Peek() == 1 {
		p.day.Set(time.Date(d.Year(), d.Month()+time.Month(by), 1, 0, 0, 0, 0, time.Local))
	} else {
		p.day.Set(d.AddDate(0, 0, 7*by))
	}
}

// title names what the page shows: the month, or the days of the week.
func (p *calendarPage) title(start time.Time) string {
	if p.mode.Get() == 1 {
		return formatDate(midnight(p.day.Get()), "yMMMM")
	}
	last := start.AddDate(0, 0, 6)
	switch {
	case start.Year() != last.Year():
		return locales.CalendarWeekTitleAcrossYears(start, last)
	case start.Month() != last.Month():
		return locales.CalendarWeekTitleAcrossMonths(start, last)
	}
	return locales.CalendarWeekTitle(start, last)
}

// calendarRow is an account's calendars, as the side lists them.
type calendarRow struct {
	acc config.Account
	r   *calRunning
}

func (a *App) calendarRows() []calendarRow {
	a.cal.version.Get()
	var out []calendarRow
	for _, acc := range a.shownAccounts.Get().List {
		if r := a.calendars[acc.ID]; r != nil {
			out = append(out, calendarRow{acc, r})
		}
	}
	return out
}

// calendarSide holds the month to go to a day, and the calendars to show.
func (a *App) calendarSide() {
	p := &a.cal
	ui.ScrollView().Key("calendar-side").Style(style.Width(268), style.Height(style.Fill), style.Padding(0, 12, 12, kit.PageSide)).Children(func() {
		ui.Column().Style(style.Gap(20)).Children(func() {
			ui.Calendar(p.day).Key("month")
			ui.For(a.calendarRows, func(row calendarRow) *calRunning { return row.r }, func(row calendarRow) {
				acc, r := row.acc, row.r
				ui.Column().Key("cals-" + acc.ID).Style(style.Gap(8)).Children(func() {
					ui.Show(func() bool { p.version.Get(); return len(a.calendars) > 1 }, func() {
						kit.Muted(acc.Label())
					})
					ui.Dynamic(func() {
						for _, cal := range r.cals.Get() {
							key := hiddenKey(acc.ID, cal.Path)
							on := ui.NewSignal(!slices.Contains(a.settings.HiddenCalendars, key))
							color := calendarColor(acc, cal)
							ui.Row().Key(key).Style(style.Gap(8), style.Align(style.Center)).Children(func() {
								name := cal.Name
								if name == "" {
									name = locales.CalendarUnnamed()
								}
								kit.Checkbox(on, name).Key("show").Style(style.Grow(1)).OnChange(func() { a.showCalendar(key, on.Peek()) })
								ui.Box().Style(style.Width(10), style.Height(10), style.Radius(5), style.NoShrink(true), style.Background(color))
							})
						}
					})
					a.calendarStatus(acc, r)
				})
			})
			a.subscriptionsSide()
		})
	})
}

func (a *App) showCalendar(key string, on bool) {
	s := a.settings
	s.HiddenCalendars = slices.DeleteFunc(s.HiddenCalendars, func(k string) bool { return k == key })
	if !on {
		s.HiddenCalendars = append(s.HiddenCalendars, key)
	}
	a.saveSettings()
}

// calStatus is what shows below an account's calendars: why they did not
// come, if they did not.
type calStatus struct {
	text     string
	signIn   bool
	noServer bool
	loading  bool
}

func calendarStatusOf(acc config.Account, st backend.Status, cals int) calStatus {
	err := st.Err
	switch {
	case st.State == backend.Failed && acc.Kind == config.KindGmail &&
		(errors.Is(err, caldav.ErrScope) || errors.Is(err, backend.ErrAuth) || errors.Is(err, oauth.ErrRevoked)):
		return calStatus{text: locales.CalendarSignInGoogle(), signIn: true}
	case errors.Is(err, caldav.ErrDisabled):
		return calStatus{text: locales.CalendarApiDisabled()}
	case errors.Is(err, caldav.ErrNoServer):
		return calStatus{noServer: true}
	case st.State == backend.Failed:
		return calStatus{text: errorText(err)}
	case st.State == backend.Offline:
		return calStatus{text: locales.CalendarOffline()}
	case err != nil:
		return calStatus{text: locales.CalendarSyncFailed(errorText(err))}
	case cals == 0:
		return calStatus{loading: true}
	}
	return calStatus{}
}

// calendarStatus says, below an account's calendars, why they did not come.
func (a *App) calendarStatus(acc config.Account, r *calRunning) {
	ui.DynamicOn(func() calStatus { return calendarStatusOf(acc, r.status.Get(), len(r.cals.Get())) }, func(st calStatus) {
		switch {
		case st.noServer:
			kit.Muted(locales.CalendarNoServer()).Selectable()
			kit.Button(locales.CalendarServerSettings()).Key("servers").OnClick(func() { a.editServers(acc) })
		case st.loading:
			kit.Muted(locales.CalendarLoading())
		case st.text != "":
			ui.Text(st.text).Style(style.FontSize(12), style.TextColor(style.Palette.Danger)).Selectable()
			if st.signIn {
				kit.Button(locales.SignInAgain()).Key("sign-in").Disabled(func() bool { return a.signing.Get() == acc.ID }).
					OnClick(func() { a.signIn(config.KindGmail, acc.ID) })
			}
		}
	})
}

// Sizes of the week.
const (
	hourHeight = 48
	gutter     = 56
)

// isToday tells, following now, whether day is today.
func isToday(now *ui.Signal[time.Time], day time.Time) func() bool {
	return func() bool { return midnight(now.Get()).Equal(day) }
}

func (a *App) weekView(start time.Time, list *ui.Memo[[]shown], now *ui.Signal[time.Time]) {
	p := &a.cal
	days := make([]time.Time, 7)
	for i := range days {
		days[i] = start.AddDate(0, 0, i)
	}
	ui.Column().Style(style.Grow(1), style.Basis(0)).Children(func() {
		ui.Row().Style(style.PaddingStart(gutter), style.PaddingY(4)).Children(func() {
			for _, d := range days {
				ui.Column().Key("head-"+d.Format("0102")).Style(style.Grow(1), style.Basis(0), style.Align(style.Center), style.Gap(2)).Children(func() {
					ui.Text(formatDate(d, "E")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
					dayNumber(d, isToday(now, d), 28, 18)
				})
			}
		})
		ui.Show(func() bool { return slices.ContainsFunc(list.Get(), shown.allDay) }, func() {
			ui.Row().Key("all-day").Style(style.PaddingStart(gutter), style.PaddingY(4)).Children(func() {
				for i, d := range days {
					ui.Column().Key("all-day-"+strconv.Itoa(i)).Style(style.Grow(1), style.Basis(0), style.Gap(2), style.Padding(0, 1, 0, 1)).Children(func() {
						ui.Dynamic(func() {
							for _, s := range list.Get() {
								if s.allDay() && s.covers(d) {
									a.eventChip(s, s.key+"@"+strconv.Itoa(i), true)
								}
							}
						})
					})
				}
			})
		})
		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(style.Palette.Border))
		ui.ScrollView().Key("hours").TrackScroll(p.hours).Style(style.Grow(1), style.Basis(0)).Children(func() {
			ui.Row().Style(style.Height(24 * hourHeight)).Children(func() {
				ui.Column().Style(style.Width(gutter)).Children(func() {
					for h := range 24 {
						ui.Box().Key("hour-" + strconv.Itoa(h)).Style(style.Height(hourHeight)).Children(func() {
							if h > 0 {
								ui.Text(formatDate(time.Date(2000, 1, 1, h, 0, 0, 0, time.Local), "jm")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.Position(style.Absolute), style.Top(-7), style.Right(8))
							}
						})
					}
				})
				for i, d := range days {
					col := ui.Box().Key("day-"+strconv.Itoa(i)).Style(style.Grow(1), style.Basis(0), style.Height(style.Fill))
					line := style.Palette.Border
					col.Draw(func(pt *ui.Painter, r ui.Rect) {
						pt.Line(r.X, r.Y, r.X, r.Y+r.H, 1, line)
						for h := 1; h < 24; h++ {
							y := r.Y + float32(h)*hourHeight
							pt.Line(r.X, y, r.X+r.W, y, 1, line)
						}
					})
					col.Children(func() {
						ui.Dynamic(func() { a.dayEvents(d, list.Get(), i) })
						ui.Show(isToday(now, d), func() {
							at := func() style.Length { return style.Percent(float32(now.Get().Sub(d).Minutes()) / (24 * 60) * 100) }
							ui.Box().Key("now").Style(style.Position(style.Absolute), style.Top(at), style.Left(0), style.Right(0), style.Height(2), style.Background(style.Palette.Accent))
						})
					})
				}
			})
		})
	})
}

// dayEvents lays the timed occurrences of a day side by side where they
// overlap, as Outlook and Google Calendar do.
func (a *App) dayEvents(day time.Time, list []shown, index int) {
	type placed struct {
		s          shown
		from, to   time.Time // the part on this day
		lane, wide int
	}
	next := day.AddDate(0, 0, 1)
	var items []placed
	for _, s := range list {
		if s.allDay() || !s.covers(day) {
			continue
		}
		from, to := s.Start, s.End
		if from.Before(day) {
			from = day
		}
		if to.After(next) {
			to = next
		}
		items = append(items, placed{s: s, from: from, to: to})
	}
	// Clusters of occurrences that overlap one another share the width.
	for i := 0; i < len(items); {
		j := i
		clusterEnd := items[i].to.Add(max(0, 20*time.Minute-items[i].to.Sub(items[i].from)))
		var lanes []time.Time
		for ; j < len(items) && (j == i || items[j].from.Before(clusterEnd)); j++ {
			shownEnd := items[j].to
			if d := shownEnd.Sub(items[j].from); d < 20*time.Minute {
				shownEnd = items[j].from.Add(20 * time.Minute)
			}
			lane := slices.IndexFunc(lanes, func(end time.Time) bool { return !end.After(items[j].from) })
			if lane < 0 {
				lane = len(lanes)
				lanes = append(lanes, shownEnd)
			} else {
				lanes[lane] = shownEnd
			}
			items[j].lane = lane
			if shownEnd.After(clusterEnd) {
				clusterEnd = shownEnd
			}
		}
		for k := i; k < j; k++ {
			items[k].wide = len(lanes)
		}
		i = j
	}
	// A block is 20 pixels high at least: one that starts late in the day,
	// as a deadline at 23:59 does, rises to stay inside the day.
	lowest := 100 - float32(20)/(24*hourHeight)*100
	for _, it := range items {
		top := min(float32(it.from.Sub(day).Minutes())/(24*60)*100, lowest)
		height := float32(it.to.Sub(it.from).Minutes()) / (24 * 60) * 100
		width := 100 / float32(it.wide)
		a.eventBlock(it.s, it.s.key+"@"+strconv.Itoa(index), top, height, width*float32(it.lane), width)
	}
}

// tint is a calendar's color laid faintly over the page, as the face of
// its events.
func tint(col style.Color, t *ui.Theme) style.Color {
	f := float32(0.18)
	if t.Dark {
		f = 0.32
	}
	bg := t.Background
	mix := func(x, y uint8) uint8 { return uint8(float32(x)*(1-f) + float32(y)*f) }
	return style.RGB(mix(bg.R, col.R), mix(bg.G, col.G), mix(bg.B, col.B))
}

// eventBlock is an occurrence in the hours of its day, top and height in
// percents of the day, left and width of its column.
func (a *App) eventBlock(s shown, key string, top, height, left, width float32) {
	c := ui.Current()
	b := ui.ButtonBase().Key(key).Style(style.Position(style.Absolute), style.Top(style.Percent(top)), style.Height(style.Percent(height)), style.MinHeight(20),
		style.Left(style.Percent(left)), style.Width(style.Percent(width)), style.Radius(4), style.Background(func() style.Color { return tint(s.color, c.Theme()) }),
		style.BorderWidth(1), style.BorderColor(style.Palette.Background), style.Overflow(style.Clip), style.PaddingStart(7), style.PaddingEnd(4), style.PaddingY(2),
		style.Justify(style.Start), style.Align(style.Start)).Label(eventLabel(s))
	b.Children(func() {
		ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Bottom(0), style.Width(3), style.Background(s.color))
		ui.Column().Children(func() {
			ui.Text(summaryOf(s.Event)).Style(style.FontSize(12), style.TextColor(style.Palette.Text), style.MaxLines(3))
			if s.End.Sub(s.Start) >= 45*time.Minute {
				ui.Text(clock(s.Start)+" – "+clock(s.End)).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.NoWrap(true))
			}
		})
	})
	a.eventDetails(b, s, key)
}

// eventChip is an occurrence on a line of its own: all day in the week,
// any in the month.
func (a *App) eventChip(s shown, key string, filled bool) {
	c := ui.Current()
	filled = filled || s.allDay()
	b := ui.ButtonBase().Key(key).Style(style.Radius(4), style.Padding(1, 6, 1, 6), style.Justify(style.Start), style.Align(style.Start), style.Overflow(style.Clip)).Label(eventLabel(s))
	if filled {
		b.Style(style.Background(func() style.Color { return tint(s.color, c.Theme()) }))
	}
	b.Children(func() {
		ui.Row().Style(style.Gap(5), style.Align(style.Center), style.Width(style.Fill)).Children(func() {
			if !filled {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(s.color))
				ui.Text(clock(s.Start)).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.NoWrap(true))
			}
			// SingleLine, not NoWrap: a title cut short asks for no
			// width, where a whole one would widen the week past the window.
			ui.Text(summaryOf(s.Event)).Style(style.FontSize(12), style.TextColor(style.Palette.Text), style.SingleLine(true), style.Grow(1), style.Basis(0))
		})
	})
	a.eventDetails(b, s, key)
}

// eventDetails opens the details of an occurrence below the element that
// shows it, when it is clicked. They stay open while the element is made
// again, as the calendars change.
func (a *App) eventDetails(b ui.Element, s shown, key string) {
	p := &a.cal
	open := ui.NewSignal(p.chosen.Peek() == key)
	ui.Watch(open.Get, func(on, _ bool) {
		switch {
		case on:
			p.chosen.Set(key)
		case p.chosen.Peek() == key:
			p.chosen.Set("")
		}
	})
	b.OnClick(func() { open.Set(true) })
	kit.Popover(b, open, func(ui.Element) {
		ui.Column().Style(style.Width(320), style.Gap(12)).Children(func() {
			ui.Row().Style(style.Gap(10), style.Align(style.Start)).Children(func() {
				ui.Box().Style(style.Width(12), style.Height(12), style.Radius(3), style.Background(s.color), style.Margin(5, 0, 5, 0))
				ui.Text(summaryOf(s.Event)).Style(style.FontSize(16), style.FontWeight(600), style.Grow(1), style.Basis(0)).Selectable()
			})
			ui.Column().Style(style.Gap(6), style.PaddingStart(22)).Children(func() {
				when := span(s.Occurrence)
				if s.Recurs {
					when = locales.CalendarRepeats(when)
				}
				ui.Text(when).Selectable()
				// The labels' column is as wide as the longest label.
				ui.Box().Style(style.Columns(style.Tracks(style.FitContent(), style.Fr(1))), style.Gap(8)).Children(func() {
					for _, f := range [][2]string{{locales.CalendarLocation(), s.Location}, {locales.CalendarOrganizer(), s.Organizer}, {locales.CalendarCalendar(), s.calendar}} {
						if f[1] == "" {
							continue
						}
						ui.Text(f[0]).Style(style.TextColor(style.Palette.TextMuted))
						ui.Text(f[1]).Selectable()
					}
				})
			})
			if d := strings.TrimSpace(s.Description); d != "" {
				ui.ScrollView().Key("description").Style(style.MaxHeight(220)).Children(func() {
					ui.Text(d).Selectable().Style(style.PaddingStart(22))
				})
			}
		})
	})
}

func summaryOf(e *calendar.Event) string {
	if s := strings.TrimSpace(e.Summary); s != "" {
		return s
	}
	return locales.CalendarNoTitle()
}

func clock(t time.Time) string { return formatDate(t.Local(), "jm") }

func dayName(t time.Time) string { return formatDate(t, "MMMEd") }

// span says when an occurrence is, as its details show it.
func span(o calendar.Occurrence) string {
	s, e := o.Start.Local(), o.End.Local()
	if o.AllDay {
		last := e.AddDate(0, 0, -1)
		if !last.After(s) {
			return dayName(s)
		}
		return dayName(s) + " – " + dayName(last)
	}
	if midnight(s).Equal(midnight(e)) || !e.After(s) {
		if !e.After(s) {
			return formatDate(s, "MMMEdjm")
		}
		return formatDate(s, "MMMEdjm") + " – " + clock(e)
	}
	return formatDate(s, "MMMEdjm") + " – " + formatDate(e, "MMMEdjm")
}

func eventLabel(s shown) string {
	return locales.CalendarEventLabel(summaryOf(s.Event), span(s.Occurrence))
}

// dayNumber is the day of the month, in the accent on today.
func dayNumber(d time.Time, today func() bool, size, font float32) {
	ui.Box().Style(style.Width(size), style.Height(size), style.Radius(size/2), style.Align(style.Center), style.Justify(style.Center),
		style.When(today, style.Background(style.Palette.Accent))).Children(func() {
		ui.Text(strconv.Itoa(d.Day())).Style(style.FontSize(font), style.When(today, style.TextColor(style.Palette.AccentText)))
	})
}

// monthChips is how many occurrences a day of the month lists.
const monthChips = 3

func (a *App) monthView(start time.Time, list *ui.Memo[[]shown], now *ui.Signal[time.Time]) {
	// The first week holds the month's first day.
	month := start.AddDate(0, 0, 6).Month()
	ui.Column().Style(style.Grow(1), style.Basis(0)).Children(func() {
		ui.Row().Style(style.PaddingY(4)).Children(func() {
			for i := range 7 {
				ui.Text(formatDate(start.AddDate(0, 0, i), "E")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.Grow(1), style.Basis(0), style.TextAlign(style.Center))
			}
		})
		ui.Column().Style(style.Grow(1), style.Basis(0)).Children(func() {
			for w := range 6 {
				ui.Row().Key("week-"+strconv.Itoa(w)).Style(style.Grow(1), style.Basis(0)).Children(func() {
					for d := range 7 {
						day := start.AddDate(0, 0, w*7+d)
						a.monthDay(day, day.Month() == month, isToday(now, day), d == 0, list)
					}
				})
			}
		})
	})
}

func (a *App) monthDay(day time.Time, inMonth bool, today func() bool, firstColumn bool, list *ui.Memo[[]shown]) {
	p := &a.cal
	cell := ui.Column().Key("cell-"+day.Format("20060102")).Style(style.Grow(1), style.Basis(0), style.Height(style.Fill), style.Padding(4), style.Gap(2), style.Overflow(style.Clip))
	line := style.Palette.Border
	cell.Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.Line(r.X, r.Y, r.X+r.W, r.Y, 1, line)
		if !firstColumn {
			pt.Line(r.X, r.Y, r.X, r.Y+r.H, 1, line)
		}
	})
	cell.Children(func() {
		ui.Row().Children(func() {
			num := ui.ButtonBase().Key("day").Style(style.Radius(12)).Label(dayName(day))
			num.Children(func() {
				ui.Show(func() bool { return inMonth || today() }, func() {
					dayNumber(day, today, 24, 13)
				}, func() {
					ui.Box().Style(style.Width(24), style.Height(24), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
						ui.Text(strconv.Itoa(day.Day())).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
					})
				})
			})
			num.OnClick(func() { p.showDay(day) })
		})
		ui.Dynamic(func() {
			var on []shown
			for _, s := range list.Get() {
				if s.covers(day) {
					on = append(on, s)
				}
			}
			// All-day ones first, as a calendar lists them.
			slices.SortStableFunc(on, func(x, y shown) int {
				if x.allDay() != y.allDay() {
					if x.allDay() {
						return -1
					}
					return 1
				}
				return 0
			})
			for i, s := range on {
				if i == monthChips && len(on) > monthChips+1 {
					more := ui.ButtonBase().Key("more").Style(style.Padding(0, 6, 0, 6), style.Radius(4))
					more.Children(func() {
						ui.Text(locales.CalendarMore(len(on)-monthChips)).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
					})
					more.OnClick(func() { p.showDay(day) })
					break
				}
				a.eventChip(s, s.key+"@"+day.Format("0102"), false)
			}
		})
	})
}
