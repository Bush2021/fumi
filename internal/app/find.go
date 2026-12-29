package app

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"runtime"
	"slices"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// zoomSteps are the sizes messages show at, as a browser's.
var zoomSteps = []float32{0.5, 0.67, 0.75, 0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.5, 3}

// zoomBy shows messages a step larger (d 1) or smaller (d -1).
func (a *App) zoomBy(d int) {
	r := a.rd()
	z := r.zoom.Peek()
	if d > 0 {
		for _, st := range zoomSteps {
			if st > z+.001 {
				r.zoom.Set(st)
				return
			}
		}
		return
	}
	for _, zoomStep := range slices.Backward(zoomSteps) {
		if zoomStep < z-.001 {
			r.zoom.Set(zoomStep)
			return
		}
	}
}

// cmdKey names a key pressed with Ctrl, or Command on macOS, as a
// shortcut shows.
func cmdKey(key string) string {
	if runtime.GOOS == "darwin" {
		return "⌘" + key
	}
	return "Ctrl+" + key
}

// find opens the find bar, or goes back to its field.
func (r *reader) find() {
	r.finding.Set(true)
	r.bar.Focus()
}

// readerKeys are the shortcuts of a thread open: finding in it, and the
// size of its messages, as a browser's.
func (a *App) readerKeys() {
	r := a.rd()
	ui.Shortcut(ui.Cmd, ui.KeyF, r.find)
	ui.Shortcut(ui.Cmd, ui.KeyEqual, func() { a.zoomBy(1) })
	// Ctrl++ where + is Shift and =.
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual, func() { a.zoomBy(1) })
	ui.Shortcut(ui.Cmd, ui.KeyMinus, func() { a.zoomBy(-1) })
	ui.Shortcut(ui.Cmd, ui.Key0, func() { r.zoom.Set(1) })
}

// zoomButton says in the toolbar how large messages show while they are
// not at their own size; a click puts them back.
func (a *App) zoomButton() {
	r := a.rd()
	ui.Show(func() bool { return r.zoom.Get() != 1 }, func() {
		tip := locales.ActionsShortcut(locales.ReaderZoomReset(), cmdKey("0"))
		kit.Button(func() string { return fmt.Sprintf("%d%%", int(math.Round(float64(r.zoom.Get())*100))) }).Key("zoom").
			Tooltip(tip).Style(textButtonLook, s.Padding(4, 8)).OnClick(func() { r.zoom.Set(1) })
	})
}

// findOpens opens, while the find bar looks for text, the folded messages
// that have it: a folded message shows nothing to find. As the bar closes,
// the thread folds back as it was.
func (a *App) findOpens() {
	r := a.rd()
	var before []int64
	var thread int64
	finding := false
	ui.Watch(r.findText, func(q, _ string) {
		if q == "" {
			if finding && r.thread.Peek() == thread {
				r.open.Replace(before...)
			}
			finding = false
			return
		}
		if !finding {
			finding, before, thread = true, r.open.PeekKeys(), r.thread.Peek()
		}
		open := slices.Clone(before)
		bodies := r.bodies.Peek()
		// An HTML message shows in one of the window's few web views: one
		// past them would wait for a view as long as the others stay open.
		views := 0
		for _, id := range before {
			if bodies[id].HTML != "" {
				views++
			}
		}
		for _, m := range ui.Untrack(func() []store.Message { return a.shownMessages(r) }) {
			if slices.Contains(open, m.ID) || !messageHas(m, bodies[m.ID], q) {
				continue
			}
			if bodies[m.ID].HTML != "" {
				if views >= maxWebViews {
					continue
				}
				views++
			}
			open = append(open, m.ID)
		}
		r.open.Replace(open...)
	})
}

// messageHas tells whether a message's text, or its header as the reader
// shows it, has q, whatever its case.
func messageHas(m store.Message, b store.Body, q string) bool {
	text := b.Text
	if text == "" {
		text = mailmime.HTMLText(b.HTML)
	}
	for _, t := range []string{text, m.Snippet, m.Subject, m.From.Label(), m.From.Addr} {
		if len(matchesIn(t, q)) > 0 {
			return true
		}
	}
	return false
}

// findText is the text the find bar looks for, "" while it is closed.
func (r *reader) findText() string {
	if !r.finding.Get() {
		return ""
	}
	return r.query.Get()
}

// setFound keeps how many matches of the find bar's text a message
// shows; -1 forgets the message.
func (r *reader) setFound(msg int64, n int) {
	r.found.Update(func(f map[int64]int) map[int64]int {
		f = maps.Clone(f)
		if n < 0 {
			delete(f, msg)
		} else {
			f[msg] = n
		}
		return f
	})
}

// findCount counts the matches of the find bar's text in the messages
// shown.
func (a *App) findCount(r *reader) int {
	if r.findText() == "" {
		return 0
	}
	found, n := r.found.Get(), 0
	for _, m := range a.shownMessages(r) {
		n += found[m.ID]
	}
	return n
}

// findHit is the match the find bar chose: its message, and which of the
// message's matches it is.
type findHit struct {
	msg int64
	k   int
}

func (a *App) findHit(r *reader) findHit {
	if a.findCount(r) == 0 {
		return findHit{}
	}
	found, i := r.found.Get(), r.current.Get()
	for _, m := range a.shownMessages(r) {
		n := found[m.ID]
		if i < n {
			return findHit{m.ID, i}
		}
		i -= n
	}
	return findHit{}
}

// matchesIn returns where text has q, whatever its case.
func matchesIn(text, q string) [][]int {
	if q == "" {
		return nil
	}
	return regexp.MustCompile("(?i)"+regexp.QuoteMeta(q)).FindAllStringIndex(text, -1)
}

var (
	findMark       = s.Of(s.Background(s.Palette.Warning.Alpha(.3)), s.Radius(2))
	findMarkChosen = s.Of(s.Background(s.Palette.Warning), s.TextColor(s.Palette.AccentText), s.Radius(2))
)

// findRuns returns the text of block from from to to as runs, with the
// matches of q in block highlighted, match mark the most.
func findRuns(block string, from, to int, q string, mark int) []ui.Span {
	var out []ui.Span
	at := from
	for k, m := range matchesIn(block, q) {
		if m[0] < from || m[1] > to {
			continue
		}
		if m[0] > at {
			out = append(out, ui.Span{Text: block[at:m[0]]})
		}
		look := findMark
		if k == mark {
			look = findMarkChosen
		}
		out = append(out, ui.Span{Text: block[m[0]:m[1]], Style: look})
		at = m[1]
	}
	if at < to {
		out = append(out, ui.Span{Text: block[at:to]})
	}
	return out
}

// findInWeb finds the find bar's text in the page a message shows in a
// web view, and moves the page's highlight to the match chosen.
func (a *App) findInWeb(r *reader, msg int64, w *webSlot) {
	page := w.view.Page()
	// active is the page's match highlighted, from 1; gen counts the
	// searches, to tell a result of the last.
	active, gen := 0, 0
	type search struct {
		q     string
		ready int
	}
	ui.Watch(func() search { return search{r.findText(), w.ready.Get()} }, func(st, _ search) {
		gen++
		g := gen
		if st.q == "" {
			if active > 0 {
				page.StopFindInPage()
			}
			active = 0
			r.setFound(msg, 0)
			return
		}
		go func() {
			res, err := page.FindInPage(st.q, mygo.FindOptions{})
			a.post(func() {
				if g != gen {
					return
				}
				if err != nil {
					res = mygo.FindResult{}
				}
				active = res.Active
				r.setFound(msg, res.Matches)
			})
		}()
	})
	ui.OnCleanup(func() {
		gen++
		r.setFound(msg, -1)
	})
	ui.Watch(func() int {
		if h := r.hit.Get(); h.msg == msg {
			return h.k
		}
		return -1
	}, func(k, _ int) {
		q := r.findText()
		if k < 0 || active == 0 || q == "" {
			return
		}
		want, from, g := k+1, active, gen
		go func() {
			at := from
			step := func(back bool) bool {
				res, err := page.FindInPage(q, mygo.FindOptions{FindNext: true, Backward: back})
				at = res.Active
				return err == nil && res.Matches > 0
			}
			if at == want {
				// Shown again, as the page scrolls to its match.
				if step(false) {
					step(true)
				}
			}
			for n := 0; at != want && n < 1000; n++ {
				if !step(want < at) {
					break
				}
			}
			a.post(func() {
				if g == gen {
					active = at
				}
			})
		}()
	})
}
