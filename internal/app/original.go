package app

import (
	"context"
	"fmt"
	"html"
	"os"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// messageMenu is the menu of a message of the thread the reader shows.
func (a *App) messageMenu(m *ui.Menu, msg store.Message) {
	if m.Item(locales.OriginalShow()).Chosen() {
		a.showOriginal(msg)
	}
	if m.Item(locales.OriginalSaveEml()).Chosen() {
		a.saveEML(msg, nil)
	}
	if m.Item(locales.OriginalPrint()).Chosen() {
		a.printMessage(msg)
	}
	a.blockMenu(m, msg)
}

// original is a message as the server keeps it, in a window of its own.
type original struct {
	msg   store.Message
	raw   []byte
	err   string
	state editor.State
	win   *mygo.Window
}

// showOriginal opens a window with the source of a message.
func (a *App) showOriginal(m store.Message) {
	o := &original{msg: m}
	o.win = mygo.NewWindow(kitWindow(mygo.WindowOptions{
		Title: locales.OriginalWindowTitle(subject(m.Subject)), Width: 860, Height: 720, MinWidth: 480, MinHeight: 360,
		Content: ui.View(func(c *ui.Context) {
			kit.Apply(c)
			a.originalView(c, o)
		}),
	}))
	relabel := mygo.App.OnLocaleChanged(func(string) { o.win.SetTitle(locales.OriginalWindowTitle(subject(m.Subject))) })
	o.win.OnClosed(func() {
		relabel()
		o.win = nil
	})
	o.win.Show()
	a.loadOriginal(o, func(fn func()) {
		a.post(func() {
			fn()
			if o.win != nil {
				o.win.Invalidate()
			}
		})
	})
}

// loadOriginal fetches the source of a message for its window; update runs
// a function on the main thread and draws the window again.
func (a *App) loadOriginal(o *original, update func(func())) {
	e := a.engine(o.msg.Account)
	if e == nil {
		o.err = locales.OriginalNoAccount()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		raw, err := e.FetchRaw(ctx, o.msg)
		update(func() {
			if err != nil {
				o.err = errorText(err)
				return
			}
			o.raw = raw
			o.state = editor.State{
				Buffer:   editor.NewBuffer(strings.ToValidUTF8(string(raw), "\uFFFD")),
				ReadOnly: true, SoftWrap: true, LineNumbers: editor.LineNumbersOff, NoFolding: true, NoActiveLine: true,
			}
		})
	}()
}

func (a *App) originalView(c *ui.Context, o *original) {
	t := c.Theme()
	ui.Column(c).Fill().Padding(kit.Top(c), kit.PageSide, kit.PageSide).Gap(12).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			kit.Title(c, locales.OriginalTitle()).Grow(1)
			if kit.Button(c.Key("save"), locales.OriginalSaveEml()).Disabled(o.raw == nil).Clicked() {
				a.saveEML(o.msg, o.raw)
			}
		})
		switch {
		case o.err != "":
			ui.Text(c, locales.OriginalLoadFailed(o.err)).TextColor(t.Danger).Selectable()
		case o.raw == nil:
			ui.Column(c).Fill().Center().Children(func() { ui.Spinner(c).Label(locales.Loading()) })
		default:
			editor.View(c.Key("source"), &o.state).Grow(1).FillWidth().Label(locales.OriginalTitle())
		}
	})
}

// emlName is the file name a message is saved as.
func emlName(m store.Message) string {
	name := strings.TrimSpace(m.Subject)
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80])
	}
	if name == "" {
		name = locales.OriginalFileName()
	}
	return safeName(name + ".eml")
}

// saveEML asks where to keep a message as an .eml file, then fetches it
// there, unless raw holds it already.
func (a *App) saveEML(m store.Message, raw []byte) {
	e := a.engine(m.Account)
	if e == nil {
		return
	}
	parent := a.win
	go func() {
		path, err := a.askSavePath(mygo.SaveDialogOptions{Parent: parent, Title: locales.OriginalSaveEmlTitle(), DefaultPath: emlName(m),
			Filters: []mygo.FileFilter{{Name: locales.OriginalEmlFilter(), Extensions: []string{"eml"}}}})
		if err != nil || path == "" {
			return
		}
		if raw == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			raw, err = e.FetchRaw(ctx, m)
			cancel()
		}
		if err == nil {
			err = os.WriteFile(path, raw, 0o644)
		}
		a.update(func() {
			if err != nil {
				a.fail(func() string { return locales.CouldNotSave(errorText(err)) })
				return
			}
			a.toasts = append(a.toasts, func() ui.Toast { return ui.Toast{Title: locales.ReaderSavedTo(path), Type: "success"} })
		})
	}()
}

// printTheme is how a message prints: dark text on white paper.
var printTheme = mailmime.Theme{Text: "#000", Link: "#0b57d0", Quote: "#ccc", Page: "#fff"}

// printPage is a message on a page of its own, below its sender,
// recipients and date; remote loads its remote images.
func printPage(m store.Message, b store.Body, remote bool) string {
	src := b.HTML
	if src == "" {
		src = "<pre style=\"white-space:pre-wrap;font:inherit;margin:0\">" + html.EscapeString(b.Text) + "</pre>"
	}
	var h strings.Builder
	h.WriteString("<div id=\"fumi-head\"><h1>" + html.EscapeString(subject(m.Subject)) + "</h1>")
	line := func(label func(string) string, list ...store.Address) {
		var out []string
		for _, ad := range list {
			if ad.Addr != "" || ad.Name != "" {
				out = append(out, fullAddress(ad))
			}
		}
		if len(out) > 0 {
			h.WriteString("<p>" + label(html.EscapeString(strings.Join(out, ", "))) + "</p>")
		}
	}
	line(locales.OriginalPrintFrom, m.From)
	line(locales.OriginalPrintTo, m.Recipients.To...)
	line(locales.OriginalPrintCc, m.Recipients.Cc...)
	if d := longDate(m.Date); d != "" {
		h.WriteString("<p>" + locales.OriginalPrintDate(d) + "</p>")
	}
	h.WriteString("</div>")
	return mailmime.Prepare(src, mailmime.Options{CIDBase: "cid/", Remote: remote, Theme: printTheme, Header: h.String()}).HTML
}

func fullAddress(ad store.Address) string {
	if ad.Name == "" {
		return ad.Addr
	}
	return ad.Name + " <" + ad.Addr + ">"
}

// printMessage opens a message in a window of its own and asks the system
// to print it.
func (a *App) printMessage(m store.Message) {
	remote := a.showsRemote(m)
	e := a.engine(m.Account)
	go func() {
		b, ok, err := a.store.Body(m.ID)
		if err == nil && !ok && e != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			if err = e.FetchBody(ctx, m); err == nil {
				b, ok, err = a.store.Body(m.ID)
			}
			cancel()
		}
		if err == nil && !ok {
			err = fmt.Errorf("the message has no body")
		}
		page := ""
		if err == nil {
			page = printPage(m, b, remote)
		}
		a.update(func() {
			if err != nil {
				a.fail(func() string { return locales.OriginalPrintFailed(errorText(err)) })
				return
			}
			win := mygo.NewWindow(mygo.WindowOptions{Title: subject(m.Subject), Width: 820, Height: 900,
				BackgroundColor: "#ffffff", Page: mygo.PageOptions{Untrusted: true}})
			relabel := mygo.App.OnLocaleChanged(func(string) { win.SetTitle(subject(m.Subject)) })
			win.OnClosed(relabel)
			p := win.Page()
			keepPage(p)
			// The window keeps its title rather than the page's address.
			p.OnPageTitleUpdated(func(e *mygo.TitleEvent) { e.PreventDefault() })
			printed := false
			p.OnDidFinishLoad(func() {
				if !printed {
					printed = true
					p.Print()
				}
			})
			p.LoadHTML(page, fmt.Sprintf("fumi://localhost/m%d/", m.ID))
			win.Show()
		})
	}()
}
