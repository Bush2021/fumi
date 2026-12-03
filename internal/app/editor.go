package app

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"

	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/locales"
)

// formatBar is the state of a toolbar over a rich text editor: the link
// its popover is writing.
type formatBar struct {
	linkOpen          bool
	linkURL, linkText string
	withText          bool // nothing was selected, so the link brings its text
}

func (fb *formatBar) openLink(doc *richtext.Document) {
	f := doc.Formatting()
	a, z := doc.Selection()
	fb.linkURL, fb.linkText = f.Link, ""
	fb.withText = a == z && f.Link == ""
	fb.linkOpen = true
}

// headingNames are the paragraph styles, by heading level.
func headingNames() []string {
	return []string{locales.EditorStyleBody(), locales.EditorStyleTitle(), locales.EditorStyleHeading(), locales.EditorStyleSubheading()}
}

// formatToolbar formats the selection of doc and shows its formats. The
// editor is focused again after the link popover; insertImage, when not
// nil, adds a button for pictures.
func formatToolbar(c *ui.Context, doc *richtext.Document, fb *formatBar, editor *ui.Handle, insertImage func()) {
	t := c.Theme()
	f := doc.Formatting()
	button := func(key string, icon *ui.SVG, label, keys string, on bool, run func()) ui.Element {
		tip := label
		if keys != "" {
			tip += " (" + keys + ")"
		}
		b := kit.IconButton(c, key, icon, label, tip).KeepFocus().Padding(5)
		if on {
			b.Background(t.Accent.Alpha(0.18))
		}
		if b.Clicked() {
			run()
		}
		return b
	}
	divider := func() { ui.Box(c).Width(1).Height(18).Background(t.Border).Margin(0, 4) }
	ui.Row(c.Key("format")).Gap(2).Wrap().AlignItems(ui.Center).Children(func() {
		names := headingNames()
		style := names[min(f.Paragraph.Heading, len(names)-1)]
		if f.ParagraphsMixed {
			style = ""
		}
		kit.Select(c.Key("heading"), &style, names, func() { doc.SetHeading(slices.Index(names, style)) }).KeepFocus().Width(96).Label(locales.EditorParagraphStyle())
		divider()
		button("bold", iconBold, locales.EditorBold(), ui.ShortcutText(ui.Cmd, ui.KeyB), f.Bold == richtext.FormatOn, doc.ToggleBold)
		button("italic", iconItalic, locales.EditorItalic(), ui.ShortcutText(ui.Cmd, ui.KeyI), f.Italic == richtext.FormatOn, doc.ToggleItalic)
		button("underline", iconUnderline, locales.EditorUnderline(), ui.ShortcutText(ui.Cmd, ui.KeyU), f.Underline == richtext.FormatOn, doc.ToggleUnderline)
		button("strike", iconStrike, locales.EditorStrikethrough(), ui.ShortcutText(ui.Cmd|ui.Shift, ui.KeyX), f.Strikethrough == richtext.FormatOn, doc.ToggleStrikethrough)
		link := button("link", iconLink, locales.EditorLink(), ui.ShortcutText(ui.Cmd, ui.KeyK), f.Link != "", func() { fb.openLink(doc) })
		kit.Popover(c, link, &fb.linkOpen, func() { fb.linkPopover(c, doc, f.Link, editor) })
		divider()
		button("bullets", iconBullets, locales.EditorBulletedList(), ui.ShortcutText(ui.Cmd|ui.Shift, ui.Key8), f.Paragraph.List == richtext.Bullets, func() { doc.ToggleList(richtext.Bullets) })
		button("numbers", iconNumbers, locales.EditorNumberedList(), ui.ShortcutText(ui.Cmd|ui.Shift, ui.Key7), f.Paragraph.List == richtext.Numbers, func() { doc.ToggleList(richtext.Numbers) })
		button("quote-block", iconQuote, locales.EditorQuote(), "", f.Paragraph.Quote, doc.ToggleQuote)
		divider()
		button("clear", iconClearFormat, locales.EditorRemoveFormatting(), "", false, func() { clearFormat(doc) })
		if insertImage != nil {
			button("image", iconImage, locales.EditorInsertPhoto(), "", false, insertImage)
		}
	})
}

// clearFormat takes the fonts, colors and styles off the selection,
// leaving its links and pictures.
func clearFormat(doc *richtext.Document) {
	doc.Format(func(a *richtext.Attributes) {
		*a = richtext.Attributes{Link: a.Link, Attachment: a.Attachment, Tag: a.Tag}
	})
}

func (fb *formatBar) linkPopover(c *ui.Context, doc *richtext.Document, current string, editor *ui.Handle) {
	apply := func() {
		url := linkTarget(fb.linkURL)
		if url == "" {
			return
		}
		if text := strings.TrimSpace(fb.linkText); fb.withText && text != "" {
			attrs := doc.TypingAttributes()
			attrs.Link = url
			doc.Insert(richtext.NewText("").Append(text, attrs))
		} else {
			doc.SetLink(url)
		}
		fb.linkOpen = false
		editor.Focus()
	}
	ui.Column(c).Width(300).Gap(10).Children(func() {
		if fb.withText {
			text := ui.TextInput(c.Key("link-text"), &fb.linkText).Placeholder(locales.EditorLinkTextPlaceholder()).Label(locales.EditorLinkText()).FillWidth().AutoFocus()
			if text.Submitted() {
				apply()
			}
		}
		url := ui.TextInput(c.Key("link-url"), &fb.linkURL).Placeholder("https://").Label(locales.EditorLinkAddress()).FillWidth()
		if !fb.withText {
			url.AutoFocus()
		}
		if url.Submitted() {
			apply()
		}
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if current != "" && kit.Button(c.Key("unlink"), locales.EditorRemoveLink()).Clicked() {
				doc.SetLink("")
				fb.linkOpen = false
				editor.Focus()
			}
			if ui.PrimaryButton(c.Key("set-link"), locales.Ok()).Disabled(strings.TrimSpace(fb.linkURL) == "").Clicked() {
				apply()
			}
		})
	})
}

// linkTarget is the URL of what the user typed as a link's address: a web
// address without its scheme gets https, an email address mailto.
func linkTarget(s string) string {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		return ""
	case strings.Contains(s, "://"), strings.HasPrefix(strings.ToLower(s), "mailto:"):
		return s
	case strings.Contains(s, "@") && !strings.Contains(s, "/"):
		return "mailto:" + s
	}
	return "https://" + s
}

// inlineImage is a picture in the text of a composer, sent in
// multipart/related and shown by its Content-ID.
type inlineImage struct {
	cid, name, typ string
	data           []byte
}

// maxInlineWidth is how wide, in pixels, a picture shows in the mail sent:
// a screenshot of a large screen at its own size would not fit the reader.
const maxInlineWidth = 640

// imageAttachment is the attachment that shows img in the editor.
func imageAttachment(img *inlineImage) (*richtext.Attachment, error) {
	src, err := ui.DecodeBitmapScaled(img.data, 2*maxInlineWidth)
	if err != nil {
		return nil, err
	}
	bw, bh := src.Size()
	w, h := float32(bw), float32(bh)
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(img.data)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
		w, h = float32(cfg.Width), float32(cfg.Height)
	}
	if w <= 0 || h <= 0 {
		return nil, errors.New("empty image")
	}
	if w > maxInlineWidth {
		h, w = h*maxInlineWidth/w, maxInlineWidth
	}
	return &richtext.Attachment{Image: src, Width: w, Height: h, Name: img.name, URL: "cid:" + img.cid, Data: img}, nil
}

// inlineImages are the pictures the composer's text holds, each once.
func (cm *composer) inlineImages() []*inlineImage {
	var out []*inlineImage
	t := cm.doc.Text()
	for _, r := range t.Runs(0, t.Len()) {
		if at := r.Attributes.Attachment; at != nil {
			if img, ok := at.Data.(*inlineImage); ok && !slices.Contains(out, img) {
				out = append(out, img)
			}
		}
	}
	return out
}

// size is how much the composer's files and pictures weigh.
func (cm *composer) size() int {
	n := 0
	for _, f := range cm.files {
		n += len(f.data)
	}
	for _, img := range cm.inlineImages() {
		n += len(img.data)
	}
	return n
}

// insertImage puts a picture at the caret.
func (a *App) insertImage(cm *composer, img *inlineImage) error {
	if cm.size()+len(img.data) > maxAttachments {
		return errors.New(locales.ComposeTooLarge())
	}
	if img.cid == "" {
		from := "fumi.local"
		if acc, ok := a.account(cm.account); ok {
			from = acc.Email
		}
		img.cid = mailout.NewMessageID(from)
	}
	at, err := imageAttachment(img)
	if err != nil {
		return err
	}
	cm.doc.InsertAttachment(at)
	return nil
}

func isPicture(typ string) bool {
	switch typ {
	case "image/png", "image/jpeg", "image/gif":
		return true
	}
	return false
}

// insertFiles puts the pictures among files in the text, at the caret,
// and attaches the rest.
func (a *App) insertFiles(cm *composer, paths []string) {
	var rest []string
	var errs []error
	for _, p := range paths {
		typ := mailout.TypeOf(p)
		if !isPicture(typ) {
			rest = append(rest, p)
			continue
		}
		data, err := os.ReadFile(p)
		if err == nil {
			err = a.insertImage(cm, &inlineImage{name: filepath.Base(p), typ: typ, data: data})
		}
		if err != nil {
			errs = append(errs, errors.New(locales.ComposeFileError(filepath.Base(p), err.Error())))
		}
	}
	if err := errors.Join(errs...); err != nil {
		cm.err = err.Error()
	}
	if len(rest) > 0 {
		a.attachFiles(cm, rest)
	}
}

// pasteInto takes a paste that brings files or a picture without text,
// as a screenshot, which the editor would drop. Text pastes as usual.
func (a *App) pasteInto(cm *composer, svc ui.Services) bool {
	d := svc.ReadClipboardData(transfer.FileList, transfer.PNG, transfer.HTML, transfer.Text)
	formats := d.Formats()
	if slices.Contains(formats, transfer.FileList) {
		if paths, err := d.Files(); err == nil && len(paths) > 0 {
			a.insertFiles(cm, paths)
			return true
		}
	}
	if slices.Contains(formats, transfer.HTML) || slices.Contains(formats, transfer.Text) || !slices.Contains(formats, transfer.PNG) {
		return false
	}
	data, err := d.Read(transfer.PNG)
	if err != nil || len(data) == 0 {
		return false
	}
	if err := a.insertImage(cm, &inlineImage{name: locales.EditorPastedImageName(), typ: "image/png", data: data}); err != nil {
		cm.err = locales.EditorCouldNotPasteImage(err.Error())
	}
	return true
}

// pickImages asks for pictures to put in the text.
func (a *App) pickImages(cm *composer) {
	parent := cm.win
	if parent == nil {
		parent = a.win
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: parent, Title: locales.EditorInsertPhoto(), Multiple: true,
			Filters: []mygo.FileFilter{{Name: locales.EditorImages(), Extensions: []string{"png", "jpg", "jpeg", "gif"}}}})
		if err != nil || len(paths) == 0 {
			return
		}
		a.update(func() {
			a.insertFiles(cm, paths)
			cm.body.Focus()
		})
	}()
}

// signature is an account's signature, as the composer puts it below
// what the user writes.
func (a *App) signature(account string) (richtext.Text, bool) {
	acc, ok := a.account(account)
	if !ok || strings.TrimSpace(acc.Signature) == "" {
		return richtext.Text{}, false
	}
	t := richtext.ParseHTML(acc.Signature)
	if strings.TrimSpace(t.PlainText()) == "" {
		return richtext.Text{}, false
	}
	return t, true
}

// sign puts the signature of the composer's account at the end of a
// composer that has just started, after a blank line, with the caret
// before it.
func (a *App) sign(cm *composer) {
	sig, ok := a.signature(cm.account)
	if !ok {
		return
	}
	add := richtext.NewText("\n\n")
	add = add.Insert(add.Len(), sig)
	t := cm.doc.Text()
	cm.doc.SetText(t.Insert(t.Len(), add))
	cm.doc.SetSelection(0, 0)
	cm.sig = sig.String()
}

// resign puts the signature of the account the composer has changed to in
// place of the one it had, unless the user has edited that one.
func (a *App) resign(cm *composer) {
	t := cm.doc.Text()
	n := t.Len()
	start := n
	if cm.sig != "" {
		m := utf8.RuneCountInString(cm.sig)
		if m > n || t.Slice(n-m, n).String() != cm.sig {
			return
		}
		start = n - m
	}
	sig, ok := a.signature(cm.account)
	var with richtext.Text
	switch {
	case ok && cm.sig != "":
		with = sig
	case ok:
		with = richtext.NewText("\n\n")
		with = with.Insert(with.Len(), sig)
	default:
		// The blank lines before the signature go with it.
		for k := 0; k < 2 && start > 0 && t.Slice(start-1, start).String() == "\n"; k++ {
			start--
		}
		with = richtext.NewText("")
	}
	cm.doc.Edit(func(e *richtext.Edit) { e.Replace(start, n, with) })
	cm.sig = ""
	if ok {
		cm.sig = sig.String()
	}
}

// endsWithSignature notes the account's signature at the end of a draft
// opened again, so that changing the account changes it.
func (a *App) endsWithSignature(cm *composer) {
	sig, ok := a.signature(cm.account)
	if !ok {
		return
	}
	s := sig.String()
	if strings.HasSuffix(cm.doc.Text().String(), s) {
		cm.sig = s
	}
}
