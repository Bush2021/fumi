package app

import (
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// copyThreads puts on the clipboard what the list shows of threads: their
// subjects, a line each, or with details every field the row has, as
// "主题：…", a paragraph each. Rows the list has not read yet, as those
// out of view after Select All, are read first.
func (a *App) copyThreads(threads []int64, details bool) {
	if len(threads) == 0 {
		return
	}
	c := ui.Current()
	rows := map[int64]store.ThreadRow{}
	var missing []int64
	for _, id := range threads {
		if r := a.list.rowOf(id); r.Thread != 0 {
			rows[id] = r
		} else {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		c.WriteClipboard(threadsText(threads, rows, details))
		return
	}
	owners := a.list.ownersOf(missing)
	go func() {
		maps.Copy(rows, a.readThreadRows(owners))
		a.post(func() { c.WriteClipboard(threadsText(threads, rows, details)) })
	}()
}

func threadsText(threads []int64, rows map[int64]store.ThreadRow, details bool) string {
	var parts []string
	for _, id := range threads {
		r := rows[id]
		if !details {
			parts = append(parts, subjectOf(r))
			continue
		}
		var lines []string
		field := func(name, value string) {
			if value != "" {
				lines = append(lines, locales.CopyField(name, value))
			}
		}
		field(locales.Subject(), r.Subject)
		from := r.From
		if r.FromName != "" && r.FromName != r.From {
			from = r.FromName + " <" + r.From + ">"
		}
		field(locales.From(), from)
		field(locales.To(), strings.Join(r.To, ", "))
		if !r.Date.IsZero() {
			field(locales.Date(), longDate(r.Date))
		}
		parts = append(parts, strings.Join(lines, "\n"))
	}
	sep := "\n"
	if details {
		sep = "\n\n"
	}
	return strings.Join(parts, sep)
}

// copyMenu adds to a row's menu the items that copy what it shows. A thread
// gone from the list while the menu was open, as one another client moved,
// copies nothing, which a toast says, and the clipboard keeps what it held.
func (a *App) copyMenu(m *ui.Menu, threads []int64) {
	listed := func() bool {
		shown := a.list.threads.Peek()
		return !slices.ContainsFunc(threads, func(id int64) bool { return !slices.Contains(shown, id) })
	}
	copying := func(fn func()) func() {
		return func() {
			if !listed() {
				a.toast(func() ui.Toast { return ui.Toast{Title: locales.CopyGone()} })
				return
			}
			fn()
		}
	}
	m.Item(locales.CopySubject(len(threads))).Shortcut(ui.Cmd, ui.KeyC).OnClick(copying(func() { a.copyThreads(threads, false) }))
	if len(threads) == 1 {
		if from := a.list.rowOf(threads[0]).From; from != "" {
			m.Item(locales.CopySender()).OnClick(copying(func() { ui.Current().WriteClipboard(from) }))
		}
	}
}
