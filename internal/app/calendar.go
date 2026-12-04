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
	status backend.Status
	cals   []caldav.Calendar
}

// calendarPage is the state of the Calendar page.
type calendarPage struct {
	mode     int       // 0 the week, 1 the month
	day      time.Time // a day the page shows, at midnight
	chosen   string    // the key of the occurrence whose details show
	open     bool
	scrolled bool // the week's hours were scrolled to the morning
	hours    ui.ScrollState
	// version changes with the calendars and with those hidden, to read
	// the occurrences again.
	version int
	cached  struct {
		from, to time.Time
		version  int
		list     []shown
	}
}

// shown is an occurrence of an event of a calendar shown.
type shown struct {
	calendar.Occurrence
	key      string
	color    ui.Color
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
		cfg.Found = func(url string) { a.update(func() { a.foundCalDAV(id, url) }) }
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &calRunning{cancel: cancel}
	cfg.Status = func(s backend.Status) { a.update(func() { r.status = s }) }
	cfg.Changed = func(cals []caldav.Calendar) {
		a.update(func() {
			r.cals = cals
			a.cal.version++
		})
	}
	e := caldav.New(cfg)
	r.engine = e
	a.calendars[acc.ID] = r
	go e.Run(ctx)
}

func (a *App) stopCalendar(id string) {
	if r, ok := a.calendars[id]; ok {
		r.cancel()
		delete(a.calendars, id)
		a.cal.version++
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
	day := midnight(p.day)
	if p.mode == 1 {
		day = time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.Local)
	}
	start := day.AddDate(0, 0, -((int(day.Weekday()) - int(first) + 7) % 7))
	if p.mode == 1 {
		return start, 42
	}
	return start, 7
}

func hiddenKey(account, path string) string { return account + " " + path }

// occurrences returns those of the calendars shown from from to to, read
// again only when the calendars or the range changed.
func (a *App) occurrences(from, to time.Time) []shown {
	p := &a.cal
	if p.cached.list != nil && p.cached.from.Equal(from) && p.cached.to.Equal(to) && p.cached.version == p.version {
		return p.cached.list
	}
	several := len(a.calendars) > 1
	list := []shown{}
	for _, acc := range a.accounts.List {
		r := a.calendars[acc.ID]
		if r == nil {
			continue
		}
		for _, cal := range r.cals {
			if slices.Contains(a.settings.HiddenCalendars, hiddenKey(acc.ID, cal.Path)) {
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
	for _, sub := range a.settings.Subscriptions {
		r := a.feeds[sub.ID]
		if r == nil || slices.Contains(a.settings.HiddenCalendars, sub.ID) {
			continue
		}
		color, name := subscriptionColor(sub), a.subscriptionName(sub)
		for _, cal := range r.cals {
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
	p.cached.from, p.cached.to, p.cached.version, p.cached.list = from, to, p.version, list
	return list
}

// calendarColor is the color the server gives a calendar, or else its
// account's.
func calendarColor(acc config.Account, cal caldav.Calendar) ui.Color {
	for _, s := range []string{cal.Color, acc.Color, config.Colors[0]} {
		if hexColor.MatchString(s) {
			return ui.Hex(s)
		}
	}
	return ui.Color{}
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

func (a *App) calendarPage(c *ui.Context) {
	p := &a.cal
	now := time.Now()
	if p.day.IsZero() {
		p.day = midnight(now)
	}
	first := c.Region().FirstWeekday
	start, n := p.span(first)
	end := start.AddDate(0, 0, n)
	list := a.occurrences(start, end)
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).Padding(kit.Top(c), kit.PageSide, 12).Gap(8).AlignItems(ui.Center).DragWindow().Children(func() {
			kit.Title(c, locales.CalendarTitle())
			ui.Box(c).Width(16)
			if kit.Button(c.Key("today"), locales.CalendarToday()).Clicked() {
				p.day, p.scrolled = midnight(now), false
			}
			prev, next := locales.CalendarPreviousWeek(), locales.CalendarNextWeek()
			if p.mode == 1 {
				prev, next = locales.CalendarPreviousMonth(), locales.CalendarNextMonth()
			}
			if kit.IconButton(c, "prev", iconChevronLeft, prev, "").Clicked() {
				p.move(-1)
			}
			if kit.IconButton(c, "next", iconChevronRight, next, "").Clicked() {
				p.move(1)
			}
			ui.Text(c, p.title(start)).FontSize(16).FontWeight(600)
			ui.Spacer(c)
			kit.Segmented(c, "mode", &p.mode, locales.CalendarWeek(), locales.CalendarMonth())
		})
		ui.Row(c).Grow(1).Basis(0).Children(func() {
			a.calendarSide(c)
			ui.Column(c).Grow(1).Basis(0).FillHeight().Padding(0, kit.PageSide, 12, 0).Children(func() {
				if p.mode == 1 {
					a.monthView(c, start, list, now)
				} else {
					a.weekView(c, start, list, now)
				}
			})
		})
	})
}

func (p *calendarPage) move(by int) {
	if p.mode == 1 {
		d := midnight(p.day)
		p.day = time.Date(d.Year(), d.Month()+time.Month(by), 1, 0, 0, 0, 0, time.Local)
	} else {
		p.day = midnight(p.day).AddDate(0, 0, 7*by)
	}
}

// title names what the page shows: the month, or the days of the week.
func (p *calendarPage) title(start time.Time) string {
	if p.mode == 1 {
		return formatDate(midnight(p.day), "yMMMM")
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

// calendarSide holds the month to go to a day, and the calendars to show.
func (a *App) calendarSide(c *ui.Context) {
	p := &a.cal
	t := c.Theme()
	ui.Scroll(c.Key("calendar-side")).Width(268).FillHeight().Padding(0, 12, 12, kit.PageSide).Children(func() {
		ui.Column(c).Gap(20).Children(func() {
			ui.Calendar(c.Key("month"), &p.day)
			for _, acc := range a.accounts.List {
				r := a.calendars[acc.ID]
				if r == nil {
					continue
				}
				ui.Column(c.Key("cals-" + acc.ID)).Gap(8).Children(func() {
					if len(a.calendars) > 1 {
						kit.Muted(c, acc.Label())
					}
					for _, cal := range r.cals {
						key := hiddenKey(acc.ID, cal.Path)
						on := !slices.Contains(a.settings.HiddenCalendars, key)
						color := calendarColor(acc, cal)
						ui.Row(c.Key(key)).Gap(8).AlignItems(ui.Center).Children(func() {
							name := cal.Name
							if name == "" {
								name = locales.CalendarUnnamed()
							}
							kit.Checkbox(c.Key("show"), &on, name).Grow(1).OnClick(func() { a.showCalendar(key, on) })
							ui.Box(c).Size(10, 10).Radius(5).Background(color)
						})
					}
					a.calendarStatus(c, acc, r, t)
				})
			}
			a.subscriptionsSide(c)
		})
	})
}

func (a *App) showCalendar(key string, on bool) {
	s := a.settings
	s.HiddenCalendars = slices.DeleteFunc(s.HiddenCalendars, func(k string) bool { return k == key })
	if !on {
		s.HiddenCalendars = append(s.HiddenCalendars, key)
	}
	a.cal.version++
	a.saveSettings()
}

// calendarStatus says, below an account's calendars, why they did not come.
func (a *App) calendarStatus(c *ui.Context, acc config.Account, r *calRunning, t *ui.Theme) {
	err := r.status.Err
	var text string
	signIn := false
	switch {
	case r.status.State == backend.Failed && acc.Kind == config.KindGmail &&
		(errors.Is(err, caldav.ErrScope) || errors.Is(err, backend.ErrAuth) || errors.Is(err, oauth.ErrRevoked)):
		text, signIn = locales.CalendarSignInGoogle(), true
	case errors.Is(err, caldav.ErrDisabled):
		text = locales.CalendarApiDisabled()
	case errors.Is(err, caldav.ErrNoServer):
		kit.Muted(c, locales.CalendarNoServer()).Selectable()
		if kit.Button(c.Key("servers"), locales.CalendarServerSettings()).Clicked() {
			a.editServers(acc)
		}
		return
	case r.status.State == backend.Failed:
		text = errorText(err)
	case r.status.State == backend.Offline:
		text = locales.CalendarOffline()
	case err != nil:
		text = locales.CalendarSyncFailed(errorText(err))
	case len(r.cals) == 0:
		kit.Muted(c, locales.CalendarLoading())
		return
	default:
		return
	}
	ui.Text(c, text).FontSize(12).TextColor(t.Danger).Selectable()
	if signIn {
		if kit.Button(c.Key("sign-in"), locales.SignInAgain()).Disabled(a.signing == acc.ID).Clicked() {
			a.signIn(config.KindGmail, acc.ID)
		}
	}
}

// Sizes of the week.
const (
	hourHeight = 48
	gutter     = 56
)

func (a *App) weekView(c *ui.Context, start time.Time, list []shown, now time.Time) {
	t := c.Theme()
	p := &a.cal
	today := midnight(now)
	days := make([]time.Time, 7)
	for i := range days {
		days[i] = start.AddDate(0, 0, i)
	}
	ui.Column(c).Grow(1).Basis(0).Children(func() {
		ui.Row(c).PaddingStart(gutter).PaddingY(4).Children(func() {
			for _, d := range days {
				ui.Column(c.Key("head-" + d.Format("0102"))).Grow(1).Basis(0).AlignItems(ui.Center).Gap(2).Children(func() {
					ui.Text(c, formatDate(d, "E")).FontSize(12).TextColor(t.TextMuted)
					dayNumber(c, d, d.Equal(today), 28, 18)
				})
			}
		})
		var anyAllDay bool
		for _, s := range list {
			anyAllDay = anyAllDay || s.allDay()
		}
		if anyAllDay {
			ui.Row(c.Key("all-day")).PaddingStart(gutter).PaddingY(4).Children(func() {
				for i, d := range days {
					ui.Column(c.Key("all-day-" + strconv.Itoa(i))).Grow(1).Basis(0).Gap(2).PaddingX(1).Children(func() {
						for _, s := range list {
							if s.allDay() && s.covers(d) {
								a.eventChip(c, s, s.key+"@"+strconv.Itoa(i), true)
							}
						}
					})
				}
			})
		}
		ui.Box(c).Height(1).FillWidth().Background(t.Border)
		if !p.scrolled {
			// The morning shows first, its first hour's label whole.
			p.hours.Y, p.scrolled = 7*hourHeight-12, true
		}
		ui.Scroll(c.Key("hours")).Grow(1).Basis(0).TrackScroll(&p.hours).Children(func() {
			ui.Row(c).Height(24 * hourHeight).Children(func() {
				ui.Column(c).Width(gutter).Children(func() {
					for h := range 24 {
						ui.Box(c.Key("hour-" + strconv.Itoa(h))).Height(hourHeight).Children(func() {
							if h > 0 {
								ui.Text(c, formatDate(time.Date(2000, 1, 1, h, 0, 0, 0, time.Local), "jm")).FontSize(11).TextColor(t.TextMuted).Absolute().Top(-7).Right(8)
							}
						})
					}
				})
				for i, d := range days {
					col := ui.Box(c.Key("day-" + strconv.Itoa(i))).Grow(1).Basis(0).FillHeight()
					line := t.Border
					col.Draw(func(pt *ui.Painter, r ui.Rect) {
						pt.Line(r.X, r.Y, r.X, r.Y+r.H, 1, line)
						for h := 1; h < 24; h++ {
							y := r.Y + float32(h)*hourHeight
							pt.Line(r.X, y, r.X+r.W, y, 1, line)
						}
					})
					col.Children(func() {
						a.dayEvents(c, d, list, i)
						if d.Equal(today) {
							at := float32(now.Sub(d).Minutes()) / (24 * 60) * 100
							ui.Box(c.Key("now")).Absolute().TopPercent(at).Left(0).Right(0).Height(2).Background(t.Accent)
						}
					})
				}
			})
		})
	})
}

// dayEvents lays the timed occurrences of a day side by side where they
// overlap, as Outlook and Google Calendar do.
func (a *App) dayEvents(c *ui.Context, day time.Time, list []shown, index int) {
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
		a.eventBlock(c, it.s, it.s.key+"@"+strconv.Itoa(index), top, height, width*float32(it.lane), width)
	}
}

// tint is a calendar's color laid faintly over the page, as the face of
// its events.
func tint(col ui.Color, t *ui.Theme) ui.Color {
	f := float32(0.18)
	if t.Dark {
		f = 0.32
	}
	bg := t.Background
	mix := func(x, y uint8) uint8 { return uint8(float32(x)*(1-f) + float32(y)*f) }
	return ui.Color{R: mix(bg.R, col.R), G: mix(bg.G, col.G), B: mix(bg.B, col.B), A: 255}
}

// eventBlock is an occurrence in the hours of its day, top and height in
// percents of the day, left and width of its column.
func (a *App) eventBlock(c *ui.Context, s shown, key string, top, height, left, width float32) {
	t := c.Theme()
	b := ui.ButtonBase(c.Key(key)).Absolute().TopPercent(top).HeightPercent(height).MinHeight(20).
		LeftPercent(left).WidthPercent(width).Radius(4).Background(tint(s.color, t)).Border(1, t.Background).
		Clip().PaddingStart(7).PaddingEnd(4).PaddingY(2).Justify(ui.Start).AlignItems(ui.Start).Label(eventLabel(s))
	b.Children(func() {
		ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(3).Background(s.color)
		ui.Column(c).Children(func() {
			ui.Text(c, summaryOf(s.Event)).FontSize(12).TextColor(t.Text).MaxLines(3)
			if s.End.Sub(s.Start) >= 45*time.Minute {
				ui.Text(c, clock(s.Start)+" – "+clock(s.End)).FontSize(11).TextColor(t.TextMuted).NoWrap()
			}
		})
	})
	a.eventDetails(c, b, s, key)
}

// eventChip is an occurrence on a line of its own: all day in the week,
// any in the month.
func (a *App) eventChip(c *ui.Context, s shown, key string, filled bool) {
	t := c.Theme()
	b := ui.ButtonBase(c.Key(key)).Radius(4).PaddingX(6).PaddingY(1).Justify(ui.Start).AlignItems(ui.Start).Label(eventLabel(s)).Clip()
	if filled || s.allDay() {
		b.Background(tint(s.color, t))
	}
	b.Children(func() {
		ui.Row(c).Gap(5).AlignItems(ui.Center).FillWidth().Children(func() {
			if !(filled || s.allDay()) {
				ui.Box(c).Size(6, 6).Radius(3).Background(s.color)
				ui.Text(c, clock(s.Start)).FontSize(12).TextColor(t.TextMuted).NoWrap()
			}
			// SingleLine, not NoWrap: a title cut short asks for no
			// width, where a whole one would widen the week past the window.
			ui.Text(c, summaryOf(s.Event)).FontSize(12).TextColor(t.Text).SingleLine().Grow(1).Basis(0)
		})
	})
	a.eventDetails(c, b, s, key)
}

// eventDetails opens the details of an occurrence below the element that
// shows it, when it is clicked.
func (a *App) eventDetails(c *ui.Context, b ui.Element, s shown, key string) {
	p := &a.cal
	if b.Clicked() {
		p.chosen, p.open = key, true
	}
	if p.chosen != key || !p.open {
		return
	}
	t := c.Theme()
	kit.Popover(c, b, &p.open, func() {
		ui.Column(c).Width(320).Gap(12).Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Start).Children(func() {
				ui.Box(c).Size(12, 12).Radius(3).Background(s.color).MarginY(5)
				ui.Text(c, summaryOf(s.Event)).FontSize(16).FontWeight(600).Selectable().Grow(1).Basis(0)
			})
			ui.Column(c).Gap(6).PaddingStart(22).Children(func() {
				when := span(s.Occurrence)
				if s.Recurs {
					when = locales.CalendarRepeats(when)
				}
				ui.Text(c, when).Selectable()
				// The labels' column is as wide as the longest label.
				ui.Grid(c).ColumnTracks(ui.FitContent(), ui.Fr(1)).Gap(8).Children(func() {
					for _, f := range [][2]string{{locales.CalendarLocation(), s.Location}, {locales.CalendarOrganizer(), s.Organizer}, {locales.CalendarCalendar(), s.calendar}} {
						if f[1] == "" {
							continue
						}
						ui.Text(c, f[0]).TextColor(t.TextMuted)
						ui.Text(c, f[1]).Selectable()
					}
				})
			})
			if d := strings.TrimSpace(s.Description); d != "" {
				ui.Scroll(c.Key("description")).MaxHeight(220).Children(func() {
					ui.Text(c, d).Selectable().PaddingStart(22)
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
func dayNumber(c *ui.Context, d time.Time, today bool, size, font float32) {
	t := c.Theme()
	box := ui.Box(c).Size(size, size).Radius(size / 2).Center()
	if today {
		box.Background(t.Accent)
	}
	box.Children(func() {
		n := ui.Text(c, strconv.Itoa(d.Day())).FontSize(font)
		if today {
			n.TextColor(t.AccentText)
		}
	})
}

// monthChips is how many occurrences a day of the month lists.
const monthChips = 3

func (a *App) monthView(c *ui.Context, start time.Time, list []shown, now time.Time) {
	t := c.Theme()
	p := &a.cal
	month := midnight(p.day).Month()
	today := midnight(now)
	ui.Column(c).Grow(1).Basis(0).Children(func() {
		ui.Row(c).PaddingY(4).Children(func() {
			for i := range 7 {
				ui.Text(c, formatDate(start.AddDate(0, 0, i), "E")).FontSize(12).TextColor(t.TextMuted).Grow(1).Basis(0).TextAlign(ui.Center)
			}
		})
		ui.Column(c).Grow(1).Basis(0).Children(func() {
			for w := range 6 {
				ui.Row(c.Key("week-" + strconv.Itoa(w))).Grow(1).Basis(0).Children(func() {
					for d := range 7 {
						day := start.AddDate(0, 0, w*7+d)
						a.monthDay(c, day, day.Month() == month, day.Equal(today), d == 0, list)
					}
				})
			}
		})
	})
}

func (a *App) monthDay(c *ui.Context, day time.Time, inMonth, today, firstColumn bool, list []shown) {
	t := c.Theme()
	p := &a.cal
	var on []shown
	for _, s := range list {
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
	cell := ui.Column(c.Key("cell-" + day.Format("20060102"))).Grow(1).Basis(0).FillHeight().Padding(4).Gap(2).Clip()
	line := t.Border
	cell.Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.Line(r.X, r.Y, r.X+r.W, r.Y, 1, line)
		if !firstColumn {
			pt.Line(r.X, r.Y, r.X, r.Y+r.H, 1, line)
		}
	})
	cell.Children(func() {
		ui.Row(c).Children(func() {
			num := ui.ButtonBase(c.Key("day")).Radius(12).Label(dayName(day))
			num.Children(func() {
				if inMonth || today {
					dayNumber(c, day, today, 24, 13)
				} else {
					ui.Box(c).Size(24, 24).Center().Children(func() {
						ui.Text(c, strconv.Itoa(day.Day())).FontSize(13).TextColor(t.TextMuted)
					})
				}
			})
			if num.Clicked() {
				p.day, p.mode, p.scrolled = day, 0, false
			}
		})
		for i, s := range on {
			if i == monthChips && len(on) > monthChips+1 {
				more := ui.ButtonBase(c.Key("more")).PaddingX(6).Radius(4)
				more.Children(func() {
					ui.Text(c, locales.CalendarMore(len(on)-monthChips)).FontSize(12).TextColor(t.TextMuted)
				})
				if more.Clicked() {
					p.day, p.mode, p.scrolled = day, 0, false
				}
				break
			}
			a.eventChip(c, s, s.key+"@"+day.Format("0102"), false)
		}
	})
}
