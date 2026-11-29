package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
)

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
		return t.Format("15:04")
	case now.Sub(t) < 6*24*time.Hour && t.Before(now):
		return [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}[t.Weekday()]
	case t.Year() == y:
		return fmt.Sprintf("%d月%d日", t.Month(), t.Day())
	}
	return t.Format("2006/1/2")
}

// longDate is a message's date in the reader.
func longDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.Local()
	return fmt.Sprintf("%d年%d月%d日 %s", t.Year(), t.Month(), t.Day(), t.Format("15:04"))
}

// readerDate is a message's date in the reader: the year only when it is
// not this one.
func readerDate(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.Local()
	hm := t.Format("15:04")
	switch {
	case t.Year() == now.Year() && t.YearDay() == now.YearDay():
		return "今天 " + hm
	case t.Year() == now.Year():
		return fmt.Sprintf("%d月%d日 %s %s", t.Month(), t.Day(), weekdays[t.Weekday()], hm)
	}
	return longDate(t)
}

// senders names a thread's writers as a list shows them.
func senders(names []string) string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if n == "" {
			n = "我"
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
func css(c ui.Color) string {
	return fmt.Sprintf("rgba(%d,%d,%d,%.3f)", c.R, c.G, c.B, float32(c.A)/255)
}

// subject is a thread's subject without the marks of replies.
func subject(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "（无主题）"
	}
	return s
}
