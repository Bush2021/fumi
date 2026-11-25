package mailmime

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/image/colornames"
)

// adapter fits the colors a message sets to the reader. In both themes a
// white background lets the reader's own show through. In the dark theme,
// as Outlook and Apple Mail do, other light backgrounds and borders go
// dark, down to the reader's background, and dark text goes light, up to
// the theme's text. Hue and chroma stay, so a red stays red. Colors on the
// right side already, a dark background or light text, stay as they are.
type adapter struct {
	dark       bool
	page, text float64 // OKLab lightness of the reader's background and text
}

func newAdapter(t Theme) *adapter {
	a := &adapter{dark: t.Dark, page: 0.25, text: 0.93}
	if c, ok := parseColor(t.Page); ok {
		a.page = toOKLab(c).l
	}
	if c, ok := parseColor(t.Text); ok {
		a.text = toOKLab(c).l
	}
	return a
}

// textProps take the text's side; every other property with a color takes
// the background's.
var textProps = map[string]bool{
	"color": true, "-webkit-text-fill-color": true, "caret-color": true, "text-decoration-color": true,
	"text": true, "link": true, "vlink": true, "alink": true, // attributes of body and font
}

func colorProp(p string) bool {
	return textProps[p] || strings.Contains(p, "color") || strings.Contains(p, "background") ||
		strings.Contains(p, "border") || strings.Contains(p, "outline") || strings.Contains(p, "shadow") ||
		p == "bgcolor" || p == "fill" || p == "stroke"
}

var (
	declRE  = regexp.MustCompile(`([A-Za-z-]+)(\s*:\s*)([^;{}]*)`)
	urlRE   = regexp.MustCompile(`(?i)url\([^)]*\)`)
	colorRE = regexp.MustCompile(`(?i)#[0-9a-f]{3,8}\b|\b(?:rgba?|hsla?)\([^)]*\)|\b[a-z]+\b`)
)

// decls rewrites the colors of CSS declarations: a style attribute, or a
// whole style sheet, whose selectors never match as properties of colors.
func (a *adapter) decls(css string) string {
	return declRE.ReplaceAllStringFunc(css, func(d string) string {
		m := declRE.FindStringSubmatch(d)
		p := strings.ToLower(m[1])
		if !colorProp(p) {
			return d
		}
		return m[1] + m[2] + a.value(p, m[3])
	})
}

// attr rewrites a color attribute, such as bgcolor, which takes no alpha:
// keep is false when the attribute should go.
func (a *adapter) attr(key, v string) (out string, keep bool) {
	c, ok := parseColor(v)
	if !ok {
		return v, true
	}
	adapted := a.adapt(c, textProps[key])
	if adapted == c {
		return v, true
	}
	c = adapted
	if c.a == 0 {
		return "", false
	}
	c.a = 1
	return c.String(), true
}

// value rewrites the colors in the value of a property, leaving its url()s.
func (a *adapter) value(prop, v string) string {
	var b strings.Builder
	last := 0
	for _, u := range urlRE.FindAllStringIndex(v, -1) {
		b.WriteString(a.colors(prop, v[last:u[0]]))
		b.WriteString(v[u[0]:u[1]])
		last = u[1]
	}
	b.WriteString(a.colors(prop, v[last:]))
	return b.String()
}

func (a *adapter) colors(prop, v string) string {
	return colorRE.ReplaceAllStringFunc(v, func(tok string) string {
		c, ok := parseColor(tok)
		if !ok {
			return tok
		}
		out := a.adapt(c, textProps[prop])
		if out == c {
			return tok
		}
		return out.String()
	})
}

func (a *adapter) adapt(c rgba, text bool) rgba {
	lab := toOKLab(c)
	switch {
	case !text && lab.l > 0.995:
		// White is the page the message was written on: the reader's own
		// background, tinted by the system, shows through instead.
		return rgba{1, 1, 1, 0}
	case !a.dark:
		return c
	case text && lab.l < 0.6:
		lab.l = a.text - lab.l*(a.text-0.6)/0.6
	case !text && lab.l > 0.5:
		lab.l = a.page + (1-lab.l)*(0.5-a.page)/0.5
	default:
		return c
	}
	out := fromOKLab(lab)
	out.a = c.a
	return out
}

// media makes a style sheet's prefers-color-scheme queries answer for the
// theme, whatever the web view thinks the system's is.
var schemeRE = regexp.MustCompile(`(?i)prefers-color-scheme\s*:\s*(dark|light)`)

func media(css string, dark bool) string {
	return schemeRE.ReplaceAllStringFunc(css, func(q string) string {
		if strings.HasSuffix(strings.ToLower(q), "dark") == dark {
			return "min-width:0px"
		}
		return "max-width:0px"
	})
}

var darkMediaRE = regexp.MustCompile(`(?i)@media[^{]*prefers-color-scheme\s*:\s*dark[^{]*\{`)

// sheet rewrites the colors of a style sheet, but for its rules for dark:
// the message wrote those for a dark page. They win where they reach, as
// the message made them win over its other rules; the rest is adapted.
func (a *adapter) sheet(css string) string {
	var b strings.Builder
	for {
		loc := darkMediaRE.FindStringIndex(css)
		if loc == nil {
			break
		}
		end := blockEnd(css, loc[1])
		b.WriteString(a.decls(css[:loc[0]]))
		b.WriteString(css[loc[0]:end])
		css = css[end:]
	}
	b.WriteString(a.decls(css))
	return b.String()
}

// blockEnd returns the index past the brace that closes the block opened
// just before i.
func blockEnd(css string, i int) int {
	depth := 1
	for ; i < len(css); i++ {
		switch css[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		case '/':
			if strings.HasPrefix(css[i:], "/*") {
				e := strings.Index(css[i+2:], "*/")
				if e < 0 {
					return len(css)
				}
				i += e + 3
			}
		}
	}
	return len(css)
}

type rgba struct{ r, g, b, a float64 } // 0..1

func (c rgba) String() string {
	to := func(v float64) int { return int(math.Round(min(max(v, 0), 1) * 255)) }
	if c.a < 1 {
		return fmt.Sprintf("rgba(%d,%d,%d,%s)", to(c.r), to(c.g), to(c.b), strconv.FormatFloat(c.a, 'f', -1, 64))
	}
	return fmt.Sprintf("#%02x%02x%02x", to(c.r), to(c.g), to(c.b))
}

// parseColor reads a CSS color: hex, rgb(), hsl() or a name.
func parseColor(s string) (rgba, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case strings.HasPrefix(s, "#"):
		h := s[1:]
		if len(h) == 3 || len(h) == 4 {
			var b strings.Builder
			for _, r := range h {
				b.WriteRune(r)
				b.WriteRune(r)
			}
			h = b.String()
		}
		if len(h) != 6 && len(h) != 8 {
			return rgba{}, false
		}
		n, err := strconv.ParseUint(h, 16, 32)
		if err != nil {
			return rgba{}, false
		}
		alpha := 1.0
		if len(h) == 8 {
			alpha = float64(n&0xff) / 255
			n >>= 8
		}
		return rgba{float64(n>>16&0xff) / 255, float64(n>>8&0xff) / 255, float64(n&0xff) / 255, alpha}, true
	case strings.HasPrefix(s, "rgb"), strings.HasPrefix(s, "hsl"):
		open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
		if open < 0 || end < open {
			return rgba{}, false
		}
		parts := strings.FieldsFunc(s[open+1:end], func(r rune) bool { return r == ',' || r == ' ' || r == '/' })
		if len(parts) < 3 {
			return rgba{}, false
		}
		var v [4]float64
		v[3] = 1
		for i := 0; i < len(parts) && i < 4; i++ {
			p := parts[i]
			pct := strings.HasSuffix(p, "%")
			f, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSuffix(p, "%"), "deg"), 64)
			if err != nil {
				return rgba{}, false
			}
			switch {
			case i == 3 && pct:
				f /= 100
			case i < 3 && s[0] == 'r' && pct:
				f /= 100
			case i < 3 && s[0] == 'r':
				f /= 255
			case i > 0 && i < 3: // saturation, lightness
				f /= 100
			}
			v[i] = f
		}
		if s[0] == 'h' {
			r, g, b := hslToRGB(v[0], v[1], v[2])
			return rgba{r, g, b, v[3]}, true
		}
		return rgba{v[0], v[1], v[2], v[3]}, true
	}
	if c, ok := colornames.Map[s]; ok {
		return rgba{float64(c.R) / 255, float64(c.G) / 255, float64(c.B) / 255, float64(c.A) / 255}, true
	}
	return rgba{}, false
}

func hslToRGB(h, s, l float64) (r, g, b float64) {
	h = math.Mod(math.Mod(h, 360)+360, 360) / 360
	f := func(n float64) float64 {
		k := math.Mod(n+h*12, 12)
		a := s * min(l, 1-l)
		return l - a*max(-1, min(k-3, 9-k, 1))
	}
	return f(0), f(8), f(4)
}

type lab struct{ l, a, b float64 }

func toLinear(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func fromLinear(c float64) float64 {
	if c <= 0.0031308 {
		return c * 12.92
	}
	return 1.055*math.Pow(c, 1/2.4) - 0.055
}

func toOKLab(c rgba) lab {
	r, g, b := toLinear(c.r), toLinear(c.g), toLinear(c.b)
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return lab{
		0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s,
	}
}

func labToLinear(p lab) (r, g, b float64) {
	l := p.l + 0.3963377774*p.a + 0.2158037573*p.b
	m := p.l - 0.1055613458*p.a - 0.0638541728*p.b
	s := p.l - 0.0894841775*p.a - 1.2914855480*p.b
	l, m, s = l*l*l, m*m*m, s*s*s
	return 4.0767416621*l - 3.3077115913*m + 0.2309699292*s,
		-1.2684380046*l + 2.6097574011*m - 0.3413193965*s,
		-0.0041960863*l - 0.7034186147*m + 1.7076147010*s
}

// fromOKLab returns the color, its chroma reduced until sRGB holds it.
func fromOKLab(p lab) rgba {
	in := func(v float64) bool { return v >= -1e-4 && v <= 1+1e-4 }
	lo, hi := 0.0, 1.0
	r, g, b := labToLinear(p)
	if !in(r) || !in(g) || !in(b) {
		for range 20 {
			k := (lo + hi) / 2
			r, g, b = labToLinear(lab{p.l, p.a * k, p.b * k})
			if in(r) && in(g) && in(b) {
				lo = k
			} else {
				hi = k
			}
		}
		r, g, b = labToLinear(lab{p.l, p.a * lo, p.b * lo})
	}
	return rgba{fromLinear(min(max(r, 0), 1)), fromLinear(min(max(g, 0), 1)), fromLinear(min(max(b, 0), 1)), 1}
}
