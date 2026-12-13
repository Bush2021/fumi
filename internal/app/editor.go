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
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"

	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/locales"
)

// formatBar is the state of a toolbar over a rich text editor: the link
// its popover is writing.
type formatBar struct {
	linkOpen          *ui.Signal[bool]
	linkURL, linkText *ui.Signal[string]
	withText          *ui.Signal[bool] // nothing was selected, so the link brings its text
}

func newFormatBar() formatBar {
	return formatBar{linkOpen: ui.NewSignal(false), linkURL: ui.NewSignal(""), linkText: ui.NewSignal(""), withText: ui.NewSignal(false)}
}

// ready makes the signals of a bar its owner left zero.
func (fb *formatBar) ready() {
	if fb.linkOpen == nil {
		*fb = newFormatBar()
	}
}

func (fb *formatBar) openLink(doc *richtext.Document) {
	fb.ready()
	f := doc.Formatting()
	a, z := doc.Selection()
	fb.linkURL.Set(f.Link)
	fb.linkText.Set("")
	fb.withText.Set(a == z && f.Link == "")
	fb.linkOpen.Set(true)
}

// headingNames are the paragraph styles, by heading level.
func headingNames() []string {
	return []string{locales.EditorStyleBody(), locales.EditorStyleTitle(), locales.EditorStyleHeading(), locales.EditorStyleSubheading()}
}

var formatDivider = s.Of(s.Width(1), s.Height(18), s.Background(s.Palette.Border), s.Margin(0, 4))

// formatToolbar formats the selection of doc and shows its formats. The
// editor is focused again after the link popover; insertImage, when not
// nil, adds a button for pictures.
func formatToolbar(doc *richtext.Document, fb *formatBar, editor *ui.Element, insertImage func()) {
	fb.ready()
	button := func(key string, icon *ui.SVG, label, keys string, on func() bool, run func()) ui.Element {
		tip := label
		if keys != "" {
			tip += " (" + keys + ")"
		}
		return kit.IconButton(key, icon, label, tip).KeepFocus().Style(s.Padding(5), s.When(on, s.Background(s.Palette.Accent.Alpha(0.18)), s.Hover(s.Background(s.Palette.Accent.Alpha(0.18))))).OnClick(run)
	}
	is := func(test func(f richtext.Formatting) bool) func() bool {
		return func() bool { return test(doc.Formatting()) }
	}
	never := func() bool { return false }
	ui.Row().Key("format").Style(s.Gap(2), s.Wrap(true), s.Align(s.Center)).Children(func() {
		names := headingNames()
		heading := ui.NewSignal("")
		ui.Watch(func() string {
			f := doc.Formatting()
			if f.ParagraphsMixed {
				return ""
			}
			return names[min(f.Paragraph.Heading, len(names)-1)]
		}, func(v, _ string) { heading.Set(v) })
		kit.Select(heading, names, func() { doc.SetHeading(slices.Index(names, heading.Peek())) }).KeepFocus().Style(s.Width(96)).Label(locales.EditorParagraphStyle())
		ui.Box().Style(formatDivider)
		button("bold", iconBold, locales.EditorBold(), ui.ShortcutText(ui.Cmd, ui.KeyB), is(func(f richtext.Formatting) bool { return f.Bold == richtext.FormatOn }), doc.ToggleBold)
		button("italic", iconItalic, locales.EditorItalic(), ui.ShortcutText(ui.Cmd, ui.KeyI), is(func(f richtext.Formatting) bool { return f.Italic == richtext.FormatOn }), doc.ToggleItalic)
		button("underline", iconUnderline, locales.EditorUnderline(), ui.ShortcutText(ui.Cmd, ui.KeyU), is(func(f richtext.Formatting) bool { return f.Underline == richtext.FormatOn }), doc.ToggleUnderline)
		button("strike", iconStrike, locales.EditorStrikethrough(), ui.ShortcutText(ui.Cmd|ui.Shift, ui.KeyX), is(func(f richtext.Formatting) bool { return f.Strikethrough == richtext.FormatOn }), doc.ToggleStrikethrough)
		link := button("link", iconLink, locales.EditorLink(), ui.ShortcutText(ui.Cmd, ui.KeyK), is(func(f richtext.Formatting) bool { return f.Link != "" }), func() { fb.openLink(doc) })
		kit.Popover(link, fb.linkOpen, func(ui.Element) { fb.linkPopover(doc, editor) })
		ui.Box().Style(formatDivider)
		button("bullets", iconBullets, locales.EditorBulletedList(), ui.ShortcutText(ui.Cmd|ui.Shift, ui.Key8), is(func(f richtext.Formatting) bool { return f.Paragraph.List == richtext.Bullets }), func() { doc.ToggleList(richtext.Bullets) })
		button("numbers", iconNumbers, locales.EditorNumberedList(), ui.ShortcutText(ui.Cmd|ui.Shift, ui.Key7), is(func(f richtext.Formatting) bool { return f.Paragraph.List == richtext.Numbers }), func() { doc.ToggleList(richtext.Numbers) })
		button("quote-block", iconQuote, locales.EditorQuote(), "", is(func(f richtext.Formatting) bool { return f.Paragraph.Quote }), doc.ToggleQuote)
		ui.Box().Style(formatDivider)
		button("clear", iconClearFormat, locales.EditorRemoveFormatting(), "", never, func() { clearFormat(doc) })
		if insertImage != nil {
			button("image", iconImage, locales.EditorInsertPhoto(), "", never, insertImage)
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

// linkPopover writes the link of the selection. It is made as it opens,
// after openLink set what it starts from.
func (fb *formatBar) linkPopover(doc *richtext.Document, editor *ui.Element) {
	apply := func() {
		url := linkTarget(fb.linkURL.Peek())
		if url == "" {
			return
		}
		if text := strings.TrimSpace(fb.linkText.Peek()); fb.withText.Peek() && text != "" {
			attrs := doc.TypingAttributes()
			attrs.Link = url
			doc.Insert(richtext.NewText("").Append(text, attrs))
		} else {
			doc.SetLink(url)
		}
		fb.linkOpen.Set(false)
		editor.Focus()
	}
	withText := fb.withText.Peek()
	ui.Column().Style(s.Width(300), s.Gap(10)).Children(func() {
		if withText {
			ui.TextInput(fb.linkText).Placeholder(locales.EditorLinkTextPlaceholder()).OnSubmit(apply).
				Key("link-text").Label(locales.EditorLinkText()).Style(s.Width(s.Fill)).AutoFocus()
		}
		url := ui.TextInput(fb.linkURL).Keyboard(ui.KeyboardURL).Placeholder("https://").OnSubmit(apply).
			Key("link-url").Label(locales.EditorLinkAddress()).Style(s.Width(s.Fill))
		if !withText {
			url.AutoFocus()
		}
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Show(func() bool { return doc.Formatting().Link != "" }, func() {
				kit.Button(locales.EditorRemoveLink()).Key("unlink").OnClick(func() {
					doc.SetLink("")
					fb.linkOpen.Set(false)
					editor.Focus()
				})
			})
			ui.PrimaryButton(locales.Ok()).Key("set-link").Disabled(func() bool { return strings.TrimSpace(fb.linkURL.Get()) == "" }).OnClick(apply)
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
	for _, f := range cm.files.Peek() {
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
		cm.err.Set(err.Error())
	}
	if len(rest) > 0 {
		a.attachFiles(cm, rest)
	}
}

// pasteInto takes a paste that brings files or a picture without text,
// as a screenshot, which the editor would drop. Text pastes as usual.
func (a *App) pasteInto(cm *composer, c *ui.Context) bool {
	d := c.Clipboard().Data(transfer.FileList, transfer.PNG, transfer.HTML, transfer.Text)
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
		cm.err.Set(locales.EditorCouldNotPasteImage(err.Error()))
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
		a.post(func() {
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
