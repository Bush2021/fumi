package app

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/locales"
)

// maxWebViews is how many HTML messages show at once. Each is a web view,
// which costs the web engine's memory; a thread shows those opened, and
// the others are collapsed.
const maxWebViews = 4

// webSlot is a web view showing an HTML message.
type webSlot struct {
	view   *mygo.WebView
	msg    int64 // the message it shows, or showed last
	holder *int  // the body showing it, nil while it is free
	html   string
	base   string              // inline images load from it, by message
	height *ui.Signal[float32] // its page's, as it measured it
	gen    int                 // counts the pages loaded, to tell a height of the page shown
	ready  *ui.Signal[int]     // gen once its page loaded
	stop   context.CancelFunc
}

// webPool keeps the web views of the window, made as HTML messages first
// need them and given to others as they close.
type webPool struct {
	slots   []*webSlot
	waiting []*webWait
	making  bool
	closed  bool // its window closed
}

// webWait is a body waiting for a web view.
type webWait struct {
	msg int64
	got func(*webSlot)
}

// take gives got a web view for msg, at once or once one is free: the
// one that showed msg last if it is free, else another. release gives it
// back, or stops waiting.
func (p *webPool) take(msg int64, got func(*webSlot)) (release func()) {
	holder := new(int)
	var free *webSlot
	for _, s := range p.slots {
		if s.holder == nil && (free == nil || s.msg == msg) {
			free = s
		}
	}
	if free != nil {
		free.msg, free.holder = msg, holder
		got(free)
		return func() { p.give(free, holder) }
	}
	w := &webWait{msg, func(s *webSlot) {
		s.msg, s.holder = msg, holder
		got(s)
	}}
	p.waiting = append(p.waiting, w)
	return func() {
		if i := slices.Index(p.waiting, w); i >= 0 {
			p.waiting = slices.Delete(p.waiting, i, i+1)
			return
		}
		for _, s := range p.slots {
			p.give(s, holder)
		}
	}
}

// give frees a web view its holder is done with, for a body waiting.
func (p *webPool) give(s *webSlot, holder *int) {
	if s.holder != holder {
		return
	}
	s.holder = nil
	p.handOn(s)
}

// handOn gives a free web view to the first body waiting.
func (p *webPool) handOn(s *webSlot) {
	if len(p.waiting) > 0 {
		w := p.waiting[0]
		p.waiting = p.waiting[1:]
		w.got(s)
	}
}

// show loads a page into the web view, unless it shows it already.
func (s *webSlot) show(html, base string) {
	if s.html == html && s.base == base {
		return
	}
	s.html, s.base = html, base
	s.height.Set(0)
	s.view.Page().LoadHTML(html, base)
}

func kitWindow(o mygo.WindowOptions) mygo.WindowOptions { return kit.Window(o) }

// makeWebView makes another web view for the pool, after the frame.
func (a *App) makeWebView(p *webPool, win *mygo.Window) {
	if p.making || len(p.slots) >= maxWebViews || win == nil {
		return
	}
	p.making = true
	win.Update(func() {
		p.making = false
		if p.closed {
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
		s := &webSlot{view: v, height: ui.NewSignal[float32](0), ready: ui.NewSignal(0)}
		page := v.Page()
		keepPage(page)
		// Measured once the DOM is there, not once the page loaded: the
		// load waits for every remote image and style sheet, which can take
		// seconds, and the message would show cut to the view's least height
		// meanwhile.
		page.OnDOMReady(func() { a.measure(s) })
		p.slots = append(p.slots, s)
		p.handOn(s)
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

// heightJS returns the height of the message, at once the first time,
// then as soon as it changes: as its images load, or as the reader's width
// changes. A message wider than the reader is scaled down to fit. It
// measures the message's own box, not the body: a message's style may give
// html and body the view's height (height:100%), which would measure the
// view itself. A very tall page shows scrolled to the part on screen.
const heightJS = `
const el = document.getElementById('fumi-mail');
if (!el) return 0;
const fit = () => {
	el.style.zoom = '';
	const w = document.documentElement.clientWidth;
	if (el.scrollWidth > w + 2) el.style.zoom = String(w / el.scrollWidth);
	return Math.ceil(el.getBoundingClientRect().bottom + scrollY + (parseFloat(getComputedStyle(el).marginBottom) || 0));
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
	ro.observe(el);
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
	a.post(func() { s.ready.Set(gen) })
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
			a.post(func() {
				if s.gen == gen {
					s.height.Set(float32(h))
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
