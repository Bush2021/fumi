// Command icons draws the app's icon and the tray's into resources: a
// dove carrying a letter on a blue tile. Run it from the module's root
// after changing the shapes.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The icon, in a 1024 square. mygo build scales it down for every size
// Windows shows, so its shapes stay few and large.
const icon = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024">
<defs><linearGradient id="tile" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#6f9bd0"/><stop offset="1" stop-color="#5481bb"/></linearGradient></defs>
<rect x="88" y="88" width="848" height="848" rx="190" fill="url(#tile)"/>
<g transform="translate(88 88) scale(.828125) translate(-8 46)">
<path d="M148 345C200 360 250 372 282 382L500 560L440 610C300 570 200 480 148 345Z" fill="#bcd3ea"/>
<path d="M552 455C590 410 630 388 670 388C700 388 718 402 728 424L704 470C690 540 640 610 560 645C500 670 430 672 372 664L310 718C290 730 250 728 225 705C205 690 195 670 192 655L430 580Z" fill="#f4f8fd"/>
<path d="M266 203C262 330 320 470 430 560C470 592 520 596 548 566C560 530 560 490 554 455C540 420 520 395 500 375C430 310 350 250 266 203Z" fill="#d3e3f2"/>
<path d="M266 203C360 260 470 330 520 380C540 405 552 430 554 458C450 440 350 380 300 300C282 270 270 240 266 203Z" fill="#eef4fb"/>
<path d="M716 424L768 460L702 470Z" fill="#c9dbee"/>
<g transform="translate(10 -6) rotate(-44 806 497)"><rect x="737" y="438" width="140" height="118" rx="10" fill="#f6f9fd"/>
<path d="M742 552L807 500L872 552" fill="none" stroke="#c8d8ea" stroke-width="5" stroke-linejoin="round"/>
<path d="M741 444L807 503L873 444" fill="none" stroke="#b0505a" stroke-width="7" stroke-linejoin="round" stroke-linecap="round"/></g>
</g></svg>`

// The tray's: the dove's silhouette, black, for Windows to tint as its
// own tray icons. While there is unread mail, a dot sits on its corner,
// cut free of the silhouette.
const (
	trayGlyph  = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><g transform="translate(.6 4) scale(.0298) translate(-140 -200)"><path d="M148 345C200 360 250 372 282 382L500 560L440 610C300 570 200 480 148 345Z"/><path d="M552 455C590 410 630 388 670 388C700 388 718 402 728 424L704 470C690 540 640 610 560 645C500 670 430 672 372 664L310 718C290 730 250 728 225 705C205 690 195 670 192 655L430 580Z"/><path d="M266 203C262 330 320 470 430 560C470 592 520 596 548 566C560 530 560 490 554 455C540 420 520 395 500 375C430 310 350 250 266 203Z"/><path d="M266 203C360 260 470 330 520 380C540 405 552 430 554 458C450 440 350 380 300 300C282 270 270 240 266 203Z"/><path d="M716 424L768 460L702 470Z"/><g transform="translate(10 -6) rotate(-44 806 497)"><rect x="737" y="438" width="140" height="118" rx="10"/></g></g></svg>`
	trayUnread = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><defs><mask id="cut"><rect width="24" height="24" fill="#fff"/><circle cx="20.5" cy="3.5" r="5" fill="#000"/></mask></defs><g mask="url(#cut)"><g transform="translate(.6 4) scale(.0298) translate(-140 -200)"><path d="M148 345C200 360 250 372 282 382L500 560L440 610C300 570 200 480 148 345Z"/><path d="M552 455C590 410 630 388 670 388C700 388 718 402 728 424L704 470C690 540 640 610 560 645C500 670 430 672 372 664L310 718C290 730 250 728 225 705C205 690 195 670 192 655L430 580Z"/><path d="M266 203C262 330 320 470 430 560C470 592 520 596 548 566C560 530 560 490 554 455C540 420 520 395 500 375C430 310 350 250 266 203Z"/><path d="M266 203C360 260 470 330 520 380C540 405 552 430 554 458C450 440 350 380 300 300C282 270 270 240 266 203Z"/><path d="M716 424L768 460L702 470Z"/><g transform="translate(10 -6) rotate(-44 806 497)"><rect x="737" y="438" width="140" height="118" rx="10"/></g></g></g><circle cx="20.5" cy="3.5" r="3.5" fill="#000"/></svg>`
)

var iconSVG = ui.MustParseSVG([]byte(icon))

var traySVG, trayUnreadSVG = ui.MustParseSVG([]byte(trayGlyph)), ui.MustParseSVG([]byte(trayUnread))

func app() {
	c := ui.Current()
	c.Root().Style(s.Background(s.Transparent))
	ui.Image(iconSVG).Style(s.Width(1024), s.Height(1024))
}

func tray(glyph *ui.SVG) func() {
	return func() {
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))
		ui.Icon(glyph).Style(s.Width(16), s.Height(16))
	}
}

// sheet draws the icon as mygo build ships it, scaled down from big, on
// Windows' light and dark taskbars, with the tray's: for looking at it.
func sheet(big ui.ImageSource) func() {
	return func() {
		c := ui.Current()
		c.Root().Style(s.Background(s.Hex("#ffffff")))
		img := func() ui.ImageSource { return big }
		ui.Row().Style(s.Padding(24), s.Gap(24), s.Align(s.End)).Children(func() {
			ui.Image(img).Style(s.Width(256), s.Height(256))
			ui.Column().Style(s.Gap(16)).Children(func() {
				for _, bg := range []string{"#eef0f3", "#1c1c1c"} {
					fg := s.Hex("#000000")
					if bg == "#1c1c1c" {
						fg = s.Hex("#ffffff")
					}
					ui.Row().Style(s.Padding(16), s.Gap(20), s.Align(s.End), s.Radius(8), s.Background(s.Hex(bg))).Children(func() {
						for _, n := range []float32{64, 48, 32, 24, 16} {
							ui.Image(img).Style(s.Width(n), s.Height(n))
						}
						for _, g := range []*ui.SVG{traySVG, trayUnreadSVG} {
							ui.Icon(g).Style(s.Width(16), s.Height(16), s.TextColor(fg))
						}
					})
				}
			})
		})
	}
}

func encode(img image.Image) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		log.Fatal(err)
	}
	return b.Bytes()
}

func main() {
	preview := flag.String("sheet", "", "draw a sheet of the icons to this PNG instead")
	flag.Parse()
	big := encode(ui.Render(app, 1024, 1024, 1))
	if *preview != "" {
		src, err := ui.DecodeImage(big)
		if err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(*preview, encode(ui.Render(sheet(src), 760, 304, 2)), 0o644); err != nil {
			log.Fatal(err)
		}
		return
	}
	dir := "resources"
	if flag.NArg() > 0 {
		dir = flag.Arg(0)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Fatal(err)
	}
	for name, b := range map[string][]byte{"icon.png": big, "tray.png": encode(ui.Render(tray(traySVG), 16, 16, 2)), "tray-unread.png": encode(ui.Render(tray(trayUnreadSVG), 16, 16, 2))} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			log.Fatal(err)
		}
	}
	fmt.Println("wrote", dir)
}
