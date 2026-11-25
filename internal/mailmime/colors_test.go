package mailmime

import (
	"strings"
	"testing"
)

var darkTheme = Theme{Text: "#ffffff", Link: "#9cf", Quote: "#555", Page: "#202020", Dark: true}

func TestParseColor(t *testing.T) {
	for in, want := range map[string]string{
		"#FFF": "#ffffff", "#0563C1": "#0563c1", "white": "#ffffff", "Black": "#000000",
		"rgb(255, 0, 0)": "#ff0000", "rgba(0,0,0,0.5)": "rgba(0,0,0,0.5)", "rgb(100% 0% 0%)": "#ff0000",
		"hsl(120, 100%, 25%)": "#008000", "#00000080": "rgba(0,0,0,0.5019607843137255)",
	} {
		c, ok := parseColor(in)
		if !ok || c.String() != want {
			t.Errorf("parseColor(%q) = %v, %v; want %s", in, c, ok, want)
		}
	}
	for _, bad := range []string{"solid", "#12", "rgb(1,2)", "transparent"} {
		if _, ok := parseColor(bad); ok {
			t.Errorf("parseColor(%q) took it as a color", bad)
		}
	}
}

func TestAdaptSides(t *testing.T) {
	a := newAdapter(darkTheme)
	white, _ := parseColor("#ffffff")
	if got := a.adapt(white, false); got.a != 0 {
		t.Errorf("a white background became %s, want it transparent", got)
	}
	light, _ := parseColor("#f6f8fa")
	if got := toOKLab(a.adapt(light, false)).l; got > 0.35 {
		t.Errorf("a light gray background has lightness %.2f, want dark", got)
	}
	black, _ := parseColor("#000000")
	if got := a.adapt(black, true).String(); got != "#ffffff" {
		t.Errorf("black text became %s, want the theme's #ffffff", got)
	}
	red, _ := parseColor("#c00000")
	got := a.adapt(red, true)
	if toOKLab(got).l < 0.6 || got.r < got.g || got.r < got.b {
		t.Errorf("dark red text became %s, want a lighter red", got)
	}
	for _, keep := range []struct {
		color string
		text  bool
	}{{"#111111", false}, {"#eeeeee", true}} {
		c, _ := parseColor(keep.color)
		if got := a.adapt(c, keep.text).String(); got != keep.color {
			t.Errorf("%s (text %v) became %s, want it kept", keep.color, keep.text, got)
		}
	}
}

func TestAdaptDeclarations(t *testing.T) {
	a := newAdapter(darkTheme)
	got := a.decls("p.MsoNormal{margin:0;font-family:Tan;color:black} a:link{color:#0563C1} td{background:#fff url(img/white.png);border:1px solid #BFBFBF}")
	for _, want := range []string{"font-family:Tan", "color:#ffffff", "background:rgba(255,255,255,0) url(img/white.png)", "a:link{"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "#BFBFBF") || strings.Contains(got, "#0563C1") {
		t.Errorf("colors left as they were: %s", got)
	}
}

func TestPrepareDark(t *testing.T) {
	src := "<html><head><style>p{color:black}</style></head><body bgcolor=\"#ffffff\"><p style=\"color:#000\">Hi</p><font color=\"black\">x</font></body></html>"
	d := Prepare(src, Options{Theme: darkTheme})
	for _, want := range []string{"p{color:#ffffff}", "<div id=\"fumi-mail\">", "color:#ffffff\">Hi", "color=\"#ffffff\""} {
		if !strings.Contains(d.HTML, want) {
			t.Errorf("missing %q in %s", want, d.HTML)
		}
	}
	light := Prepare(src, Options{Theme: Theme{Text: "#1a1a1a", Link: "#06c", Quote: "#ccc", Page: "#f3f3f3"}})
	if strings.Contains(light.HTML, "bgcolor") || !strings.Contains(light.HTML, "p{color:black}") || !strings.Contains(light.HTML, "color=\"black\"") {
		t.Errorf("the light theme should drop only the white background: %s", light.HTML)
	}
}

// A message's rules for dark often recolor only its text (a JetBlue
// offer: p and span go light, its white tables and navy headings stay), so
// what they leave is adapted as any message's.
func TestPrepareOwnDarkScheme(t *testing.T) {
	src := "<style>body{background:#fff}@media (prefers-color-scheme: dark){p{color:#f6f6f6 !important}.card{background:#fff !important}}@media (prefers-color-scheme: light){p{color:red}}</style>" +
		"<table bgcolor=\"#E7E7E7\"><tr><td><h1 style=\"color:#000064\">Eyeing</h1><p>x</p></td></tr></table>"
	d := Prepare(src, Options{Theme: darkTheme})
	for _, want := range []string{
		"body{background:rgba(255,255,255,0)}",
		"@media (min-width:0px){p{color:#f6f6f6 !important}.card{background:#fff !important}}",
		"@media (max-width:0px){p{color:red}}",
	} {
		if !strings.Contains(d.HTML, want) {
			t.Errorf("missing %q in %s", want, d.HTML)
		}
	}
	if strings.Contains(d.HTML, "#E7E7E7") || strings.Contains(d.HTML, "#000064") {
		t.Errorf("colors outside the dark rules left as they were: %s", d.HTML)
	}
}

func TestBlockEnd(t *testing.T) {
	css := "a{b{c}/* } */d{}}rest"
	if got := css[blockEnd(css, 2):]; got != "rest" {
		t.Errorf("blockEnd left %q", got)
	}
}
