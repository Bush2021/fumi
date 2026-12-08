package app

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"

	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// region is the user's regional formats, once the app runs: dates are
// written in the app's language the way the user set them, as a 24-hour
// clock in English.
var region atomic.Pointer[i18n.Region]

// watchRegion keeps region current. Main thread only.
func watchRegion() {
	r := mygo.App.Region()
	region.Store(&r)
	mygo.App.OnRegionChanged(func(r mygo.Region) { region.Store(&r) })
}

// formatDate writes t's fields that skeleton names, as CLDR's "MMMd", in
// the app's language and the user's formats.
func formatDate(t time.Time, skeleton string) string {
	loc := i18n.Locale()
	if r := region.Load(); r != nil {
		loc = r.FormatLocale(loc)
	}
	return i18n.FormatDate(loc, t, i18n.DateOptions{Skeleton: skeleton})
}

// shortDate is a message's date in a list: the time today, the day this
// year, the full date before.
func shortDate(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.Local()
	y, m, d := now.Date()
	switch {
	case t.Year() == y && t.Month() == m && t.Day() == d:
		return formatDate(t, "jm")
	case now.Sub(t) < 6*24*time.Hour && t.Before(now):
		return formatDate(t, "E")
	case t.Year() == y:
		return formatDate(t, "MMMd")
	}
	return formatDate(t, "yMd")
}

// longDate is a message's date in the reader.
func longDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return formatDate(t.Local(), "yMMMdjm")
}

// readerDate is a message's date in the reader: the year only when it is
// not this one.
func readerDate(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.Local()
	switch {
	case t.Year() == now.Year() && t.YearDay() == now.YearDay():
		return locales.FormatToday(formatDate(t, "jm"))
	case t.Year() == now.Year():
		return formatDate(t, "MMMEdjm")
	}
	return longDate(t)
}

// senders names a thread's writers as a list shows them.
func senders(names []string) string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if n == "" {
			n = locales.Me()
		} else if len(names) > 1 {
			n = firstName(n)
		}
		out = append(out, n)
	}
	if len(out) > 3 {
		out = append(out[:1], "…", out[len(out)-1])
	}
	return strings.Join(out, ", ")
}

// names are the first names of several people, a name alone whole.
func names(all []string) []string {
	if len(all) < 2 {
		return all
	}
	out := make([]string, len(all))
	for i, n := range all {
		out[i] = firstName(n)
	}
	return out
}

// firstName is the given name of a Western name, and a Chinese one whole.
func firstName(n string) string {
	if f := strings.Fields(n); len(f) > 1 && !strings.ContainsFunc(n, func(r rune) bool { return r > 0x2e80 }) {
		return f[0]
	}
	return n
}

func addressList(list []store.Address) string {
	out := make([]string, len(list))
	for i, a := range list {
		out[i] = a.Label()
	}
	return strings.Join(out, ", ")
}

// size is a number of bytes as people read it.
func size(n uint32) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", (n+512)>>10)
	}
	return fmt.Sprintf("%d B", n)
}

// css writes a color for a style sheet.
func css(c style.Color) string {
	return fmt.Sprintf("rgba(%d,%d,%d,%.3f)", c.R, c.G, c.B, float32(c.A)/255)
}

// subject is a thread's subject without the marks of replies.
func subject(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return locales.NoSubject()
	}
	return s
}
