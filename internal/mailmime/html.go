package mailmime

import (
	"bytes"
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// HTMLText is the text an HTML part shows, for snippets and search: the
// words of its body, with blocks on lines of their own.
func HTMLText(src string) string {
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(src))
	skip := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return b.String()
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			a := atom.Lookup(name)
			switch a {
			case atom.Script, atom.Style, atom.Head, atom.Title, atom.Template:
				skip++
			case atom.Br, atom.P, atom.Div, atom.Tr, atom.Li, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Blockquote, atom.Table:
				b.WriteByte('\n')
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			switch atom.Lookup(name) {
			case atom.Script, atom.Style, atom.Head, atom.Title, atom.Template:
				if skip > 0 {
					skip--
				}
			case atom.Td, atom.Th:
				b.WriteByte(' ')
			}
		case html.TextToken:
			if skip == 0 {
				b.Write(z.Text())
			}
		}
	}
}

// Theme is how an HTML message without colors of its own looks: in the
// app's colors, over the reader's layer.
type Theme struct {
	Text, Link, Quote string // CSS colors
	// Page is the color behind the message, which light backgrounds of a
	// message take in the dark theme.
	Page string
	// Dark adapts the colors a message sets to a dark page.
	Dark bool
}

// Options say how Prepare shows an HTML message.
type Options struct {
	// CIDBase is the URL that a cid: reference's Content-ID follows, as
	// "cid/", relative to the page's.
	CIDBase string
	// Remote loads the images of other sites, which tell the sender that the
	// message was read and from where.
	Remote bool
	Theme  Theme
	// Header, HTML, shows above the message on a page of its own, as one
	// printed, which scrolls rather than being measured.
	Header string
	// Trim leaves out the quotation a reply ends with, as mail clients
	// mark it.
	Trim bool
}

// Document is an HTML message made safe to show in a web view.
type Document struct {
	HTML string
	// Remote counts the images of other sites, shown only with
	// Options.Remote.
	Remote int
	// Trimmed tells that Options.Trim left a quotation out.
	Trimmed bool
}

// unsafeTags are dropped with what they hold.
var unsafeTags = map[atom.Atom]bool{
	atom.Script: true, atom.Noscript: true, atom.Iframe: true, atom.Frame: true, atom.Frameset: true,
	atom.Object: true, atom.Embed: true, atom.Applet: true, atom.Base: true, atom.Meta: true,
	atom.Link: true, atom.Title: true, atom.Input: true, atom.Button: true, atom.Select: true,
	atom.Textarea: true, atom.Audio: true, atom.Video: true, atom.Template: true, atom.Svg: true,
	atom.Math: true,
}

// Prepare parses an HTML message and writes it again as a page that runs
// none of its scripts, submits no form, loads nothing from other sites
// unless o.Remote, and shows its cid: images from o.CIDBase. Its Content
// Security Policy enforces this whatever the cleaning missed.
func Prepare(src string, o Options) Document {
	root, err := html.Parse(strings.NewReader(src))
	if err != nil {
		root, _ = html.Parse(strings.NewReader(html.EscapeString(src)))
	}
	var d Document
	ad := newAdapter(o.Theme)
	var styles []*html.Node
	var body *html.Node
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			switch c.Type {
			case html.CommentNode, html.DoctypeNode:
				n.RemoveChild(c)
			case html.ElementNode:
				switch {
				case c.DataAtom == atom.Style:
					if t := c.FirstChild; t != nil && t.Type == html.TextNode {
						t.Data = media(ad.sheet(t.Data), o.Theme.Dark)
					}
					n.RemoveChild(c)
					styles = append(styles, c)
				case unsafeTags[c.DataAtom] || c.Namespace != "":
					n.RemoveChild(c)
				case c.DataAtom == atom.Form:
					// Its fields are gone; its text stays, walked in its place.
					if first := c.FirstChild; first != nil {
						next = first
					}
					unwrap(n, c)
				default:
					if c.DataAtom == atom.Body {
						body = c
					}
					clean(c, o, &d, ad)
					walk(c)
				}
			}
			c = next
		}
	}
	walk(root)
	if o.Trim && body != nil {
		d.Trimmed = trim(body)
	}

	var b bytes.Buffer
	b.WriteString("<!doctype html><html><head><meta charset=\"utf-8\">")
	// The page's own origin serves its cid: images, whatever form the web
	// view gives a custom scheme (WebView2 serves it from http://<scheme>.localhost).
	img := "'self' data:"
	if o.Remote {
		img += " https: http:"
	}
	b.WriteString("<meta http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'; img-src " + img +
		"; style-src 'unsafe-inline'; font-src data:; form-action 'none'; base-uri 'none'\">")
	b.WriteString("<base target=\"_blank\"><style>")
	b.WriteString(baseCSS)
	b.WriteString("body{color:" + o.Theme.Text + ";background:transparent}a{color:" + o.Theme.Link +
		"}blockquote{border-left-color:" + o.Theme.Quote + "}")
	if o.Header != "" {
		b.WriteString(pageCSS)
	}
	b.WriteString("</style>")
	for _, s := range styles {
		html.Render(&b, s)
	}
	b.WriteString("</head><body>" + o.Header + "<div id=\"fumi-mail\"")
	if body != nil {
		// The body's own look goes to a box of ours, as the page's body
		// keeps our styles.
		for _, a := range body.Attr {
			b.WriteString(" " + a.Key + "=\"" + html.EscapeString(a.Val) + "\"")
		}
	}
	b.WriteString(">")
	if body != nil {
		for c := body.FirstChild; c != nil; c = c.NextSibling {
			html.Render(&b, c)
		}
	}
	b.WriteString("</div></body></html>")
	d.HTML = b.String()
	return d
}

// The page never scrolls: the reader around it does, at the message's
// height. The message's box holds its children's margins, so that its
// height counts them.
const baseCSS = "html,body{margin:0;padding:0}html{overflow:hidden}body,#fumi-mail{display:flow-root}" +
	"body{font:14px/1.5 'Segoe UI Variable Text','Segoe UI','Microsoft YaHei UI',-apple-system,'PingFang SC',sans-serif;overflow-wrap:break-word}" +
	"img{max-width:100%;height:auto}pre{white-space:pre-wrap}" +
	"blockquote{margin:0 0 0 4px;padding-left:12px;border-left:2px solid #ccc}"

// pageCSS styles a message on a page of its own, below its Header.
// A page without margins prints without the browser's header and footer,
// which show the page's address.
const pageCSS = "html{overflow:visible}body{margin:32px}@page{margin:0}@media print{body{margin:16mm}}" +
	"#fumi-head{margin-bottom:20px;padding-bottom:12px;border-bottom:1px solid #ccc}" +
	"#fumi-head h1{font-size:20px;font-weight:600;margin:0 0 8px}#fumi-head p{margin:2px 0;color:#555}"

// clean removes what an element must not do: handlers, scripts in URLs,
// and loads from other sites, and adapts its colors.
func clean(n *html.Node, o Options, d *Document, ad *adapter) {
	attrs := n.Attr[:0]
	for _, a := range n.Attr {
		key := strings.ToLower(a.Key)
		val := strings.TrimSpace(a.Val)
		lower := strings.ToLower(val)
		switch {
		case strings.HasPrefix(key, "on"), key == "srcdoc", key == "formaction", key == "action", key == "srcset":
			continue
		case key == "href" || key == "src" || key == "background" || key == "poster":
			if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "vbscript:") ||
				(strings.HasPrefix(lower, "data:") && key == "href") {
				continue
			}
			if key == "href" {
				break
			}
			if strings.HasPrefix(lower, "cid:") {
				a.Val = o.CIDBase + cidPath(val[4:])
				break
			}
			if strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") || strings.HasPrefix(lower, "//") {
				d.Remote++
				if !o.Remote {
					continue
				}
			}
		case key == "style":
			a.Val = ad.decls(a.Val)
		case key == "bgcolor" || key == "text" || key == "link" || key == "vlink" || key == "alink" || (key == "color" && n.DataAtom == atom.Font):
			v, keep := ad.attr(key, a.Val)
			if !keep {
				continue
			}
			a.Val = v
		}
		a.Key = key
		attrs = append(attrs, a)
	}
	n.Attr = attrs
}

func cidPath(id string) string {
	id = strings.Trim(id, "<> ")
	if u, err := url.PathUnescape(id); err == nil {
		id = u
	}
	return url.PathEscape(id)
}

// quoteStart tells an element that starts the quotation a reply ends
// with, as Gmail, Outlook, Thunderbird, Apple Mail, Yahoo and Proton mark
// it.
func quoteStart(n *html.Node) bool {
	for _, a := range n.Attr {
		switch a.Key {
		case "class":
			for c := range strings.FieldsSeq(a.Val) {
				switch c {
				case "gmail_quote", "gmail_quote_container", "moz-cite-prefix", "yahoo_quoted", "protonmail_quote":
					return true
				}
			}
		case "id":
			if a.Val == "appendonsend" || a.Val == "divRplyFwdMsg" {
				return true
			}
		case "type":
			if n.DataAtom == atom.Blockquote && strings.EqualFold(a.Val, "cite") {
				return true
			}
		}
	}
	return false
}

// forwarded tells the text that heads a message forwarded, which shows
// whole.
var forwarded = []string{"Forwarded message", "Original Message", "转发的邮件", "原始邮件"}

// trim removes from body the quotation it ends with, and what follows it:
// nothing but space, else it trims nothing.
func trim(body *html.Node) bool {
	var start *html.Node
	var find func(n *html.Node)
	find = func(n *html.Node) {
		for c := n.FirstChild; c != nil && start == nil; c = c.NextSibling {
			if c.Type == html.ElementNode && quoteStart(c) {
				start = c
				return
			}
			find(c)
		}
	}
	find(body)
	if start == nil {
		return false
	}
	text := textOf(start)
	for _, f := range forwarded {
		if strings.Contains(text, f) {
			return false
		}
	}
	var after strings.Builder
	for n := start; n != body; n = n.Parent {
		for s := n.NextSibling; s != nil; s = s.NextSibling {
			after.WriteString(textOf(s))
		}
	}
	if strings.TrimSpace(after.String()) != "" {
		return false
	}
	for n := start; n != body; n = n.Parent {
		for s := n.NextSibling; s != nil; {
			next := s.NextSibling
			n.Parent.RemoveChild(s)
			s = next
		}
	}
	start.Parent.RemoveChild(start)
	return true
}

// textOf is the text n holds.
func textOf(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(textOf(c))
	}
	return b.String()
}

// unwrap moves c's children in its place, before removing it.
func unwrap(parent, c *html.Node) {
	for k := c.FirstChild; k != nil; {
		next := k.NextSibling
		c.RemoveChild(k)
		parent.InsertBefore(k, c)
		k = next
	}
	parent.RemoveChild(c)
}
