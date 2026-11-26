package app

import (
	"context"
	"fmt"
	"html"
	"os"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
)

// messageMenu is the menu of a message of the thread the reader shows.
func (a *App) messageMenu(m *ui.Menu, msg store.Message) {
	if m.Item("显示原始邮件").Chosen() {
		a.showOriginal(msg)
	}
	if m.Item("存为 .eml…").Chosen() {
		a.saveEML(msg, nil)
	}
	if m.Item("打印…").Chosen() {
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
		Title: "原始邮件：" + subject(m.Subject), Width: 860, Height: 720, MinWidth: 480, MinHeight: 360,
		Content: ui.View(func(c *ui.Context) {
			kit.Apply(c)
			a.originalView(c, o)
		}),
	}))
	o.win.OnClosed(func() { o.win = nil })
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
		o.err = "这个账户已经不在了。"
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
			kit.Title(c, "原始邮件").Grow(1)
			if ui.Button(c.Key("save"), "存为 .eml…").Disabled(o.raw == nil).Clicked() {
				a.saveEML(o.msg, o.raw)
			}
		})
		switch {
		case o.err != "":
			ui.Text(c, "没能载入："+o.err).TextColor(t.Danger).Selectable()
		case o.raw == nil:
			ui.Column(c).Fill().Center().Children(func() { ui.Spinner(c).Label("正在载入") })
		default:
			editor.View(c.Key("source"), &o.state).Grow(1).FillWidth().Label("原始邮件")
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
		name = "邮件"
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
		path, err := a.askSavePath(mygo.SaveDialogOptions{Parent: parent, Title: "存为 .eml", DefaultPath: emlName(m),
			Filters: []mygo.FileFilter{{Name: "邮件", Extensions: []string{"eml"}}}})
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
				a.notice = "没能保存：" + errorText(err)
				return
			}
			a.toasts = append(a.toasts, ui.Toast{Title: "已保存到 " + path, Type: "success"})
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
	line := func(label string, list ...store.Address) {
		var out []string
		for _, ad := range list {
			if ad.Addr != "" || ad.Name != "" {
				out = append(out, fullAddress(ad))
			}
		}
		if len(out) > 0 {
			h.WriteString("<p>" + label + "：" + html.EscapeString(strings.Join(out, ", ")) + "</p>")
		}
	}
	line("发件人", m.From)
	line("收件人", m.Recipients.To...)
	line("抄送", m.Recipients.Cc...)
	if d := longDate(m.Date); d != "" {
		h.WriteString("<p>日期：" + d + "</p>")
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
	remote := a.reader.remote[m.ID] || slices.Contains(a.settings.RemoteFrom, m.From.Addr)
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
				a.notice = "没能打印：" + errorText(err)
				return
			}
			win := mygo.NewWindow(mygo.WindowOptions{Title: subject(m.Subject), Width: 820, Height: 900,
				BackgroundColor: "#ffffff", Page: mygo.PageOptions{Untrusted: true}})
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
