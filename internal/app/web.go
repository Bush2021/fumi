package app

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"

	"github.com/Bush2021/fumi/locales"
)

// maxWebViews is how many HTML messages show at once. Each is a web view,
// which costs the web engine's memory; a thread shows those opened, and
// the others are collapsed.
const maxWebViews = 4

// webSlot is a web view showing an HTML message.
type webSlot struct {
	view   *mygo.WebView
	msg    int64
	html   string
	base   string  // inline images load from it, by message
	height float32 // its page's, as it measured it
	seen   int     // the frame that last showed it
	gen    int     // counts the pages loaded, to tell a height of the page shown
	stop   context.CancelFunc
}

// webPool keeps the web views of the window, made as HTML messages first
// need them and given to others as they close.
type webPool struct {
	slots  []*webSlot
	frame  int
	making bool
}

// acquire returns the web view showing msg, or one no message showed in
// the frames before, nil when every one shows another.
func (p *webPool) acquire(msg int64) *webSlot {
	var free *webSlot
	for _, s := range p.slots {
		if s.msg == msg {
			s.seen = p.frame
			return s
		}
		if s.seen < p.frame-1 && (free == nil || s.seen < free.seen) {
			free = s
		}
	}
	if free != nil {
		free.msg, free.seen = msg, p.frame
	}
	return free
}

// show loads a page into the web view, unless it shows it already.
func (s *webSlot) show(html, base string) {
	if s.html == html && s.base == base {
		return
	}
	s.html, s.base, s.height = html, base, 0
	s.view.Page().LoadHTML(html, base)
}

func kitWindow(o mygo.WindowOptions) mygo.WindowOptions { return kit.Window(o) }

// makeWebView makes another web view for the pool, after the frame.
func (a *App) makeWebView() {
	if a.web.making || len(a.web.slots) >= maxWebViews || a.win == nil {
		return
	}
	a.web.making = true
	win := a.win
	win.Update(func() {
		a.web.making = false
		if a.win != win {
			return
		}
		v, err := win.NewWebView(mygo.WebViewOptions{
			Transparent:       true,
			ScrollToContainer: true,
			Page:              mygo.PageOptions{Untrusted: true},
		})
		if err != nil {
			log.Printf("web view: %v", err)
			a.fail(func() string { return locales.WebCannotShowHTML(err.Error()) })
			return
		}
		s := &webSlot{view: v, seen: -10}
		page := v.Page()
		keepPage(page)
		page.OnDidFinishLoad(func() { a.measure(s) })
		a.web.slots = append(a.web.slots, s)
	})
}

// keepPage keeps a page that shows a message where it is: its links open
// in the browser.
func keepPage(page *mygo.Page) {
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		e.PreventDefault()
		if e.UserInitiated {
			openLink(e.URL)
		}
	})
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if req.UserInitiated {
			openLink(req.URL)
		}
		return nil
	})
}

// openLink opens a link of a message in the browser.
func openLink(raw string) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return
	}
	if err := mygo.Shell.OpenExternal(u.String()); err != nil {
		log.Printf("open link: %v", err)
	}
}

// heightJS returns the height of the message's page, at once the first
// time, then as soon as it changes: as its images load, or as the reader's
// width changes. A message wider than the reader is scaled down to fit.
const heightJS = `
const el = document.getElementById('fumi-mail');
if (!el) return 0;
const fit = () => {
	el.style.zoom = '';
	const w = document.documentElement.clientWidth;
	if (el.scrollWidth > w + 2) el.style.zoom = String(w / el.scrollWidth);
	return Math.ceil(document.body.getBoundingClientRect().height);
};
if (window.fumiHeight === undefined) {
	window.fumiHeight = fit();
	return window.fumiHeight;
}
return await new Promise(resolve => {
	const ro = new ResizeObserver(() => {
		const h = fit();
		if (h !== window.fumiHeight) {
			window.fumiHeight = h;
			ro.disconnect();
			resolve(h);
		}
	});
	ro.observe(document.documentElement);
	ro.observe(document.body);
});
`

// measure follows the height of the page a web view loaded, which the
// view gives its element, so that the reader scrolls the whole message.
func (a *App) measure(s *webSlot) {
	if s.stop != nil {
		s.stop()
	}
	s.gen++
	gen := s.gen
	ctx, stop := context.WithCancel(context.Background())
	s.stop = stop
	page := s.view.Page()
	go func() {
		for {
			v, err := page.EvalContext(ctx, heightJS)
			if err != nil {
				return
			}
			h, ok := v.(float64)
			if !ok {
				return
			}
			a.update(func() {
				if s.gen == gen {
					s.height = float32(h)
				}
			})
		}
	}()
}

// ServeFumi serves the fumi: scheme, from which HTML messages load the
// images they carry: fumi://localhost/m<message>/cid/<Content-ID>.
func (a *App) ServeFumi(w http.ResponseWriter, r *http.Request) {
	msg, cid, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/m"), "/cid/")
	id, err := strconv.ParseInt(msg, 10, 64)
	if err != nil || !ok {
		log.Printf("fumi: no part at %s", r.URL)
		http.NotFound(w, r)
		return
	}
	if u, err := url.PathUnescape(cid); err == nil {
		cid = u
	}
	typ, data, ok := a.store.InlinePart(id, cid)
	if !ok {
		log.Printf("fumi: message %d has no part %q", id, cid)
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Cache-Control", "max-age=86400")
	w.Write(data)
}
