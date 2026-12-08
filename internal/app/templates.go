package app

import (
	"slices"
	"strings"
	"unicode/utf8"

	kit "github.com/Bush2021/mygo-kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/locales"
)

// templateButton offers the templates to write from, and to keep what the
// composer holds as one.
func (a *App) templateButton(cm *composer) {
	kit.IconButton("templates", iconTemplate, locales.TemplatesTemplates(), locales.TemplatesTemplates()).Menu(func(m *ui.Menu) {
		for _, tp := range a.templates.List {
			m.Item(tp.Name).OnClick(func() {
				a.useTemplate(cm, tp)
			})
		}
		if len(a.templates.List) > 0 {
			m.Separator()
		}
		m.Item(locales.TemplatesSaveAs()).OnClick(func() {
			cm.templateName.Set(strings.TrimSpace(cm.subject.Peek()))
			cm.templateErr.Set("")
			cm.naming.Set(true)
		})
	})
}

// useTemplate puts a template's text where the caret is, and its subject
// in a composer without one.
func (a *App) useTemplate(cm *composer, tp config.Template) {
	if strings.TrimSpace(cm.subject.Peek()) == "" {
		cm.subject.Set(tp.Subject)
	}
	cm.doc.Insert(richtext.ParseHTML(tp.HTML))
	cm.body.Focus()
}

// templateHTML is what a composer holds, without its signature, as a
// template keeps it.
func templateHTML(cm *composer) string {
	t := cm.doc.Text()
	n := t.Len()
	if m := utf8.RuneCountInString(cm.sig); cm.sig != "" && m <= n && t.Slice(n-m, n).String() == cm.sig {
		end := n - m
		// The blank lines before the signature go with it.
		for k := 0; k < 2 && end > 0 && t.Slice(end-1, end).String() == "\n"; k++ {
			end--
		}
		t = t.Slice(0, end)
	}
	if strings.TrimSpace(t.PlainText()) == "" {
		return ""
	}
	return strings.TrimPrefix(t.HTML(), `<meta charset="utf-8">`)
}

func (a *App) templateDialog(cm *composer) {
	ui.Dialog(cm.naming, func(panel ui.Element) {
		name := func() string { return strings.TrimSpace(cm.templateName.Get()) }
		exists := func() bool {
			n := name()
			return slices.ContainsFunc(a.templates.List, func(tp config.Template) bool { return tp.Name == n })
		}
		ui.Column().Style(s.Width(400), s.Gap(14)).Children(func() {
			ui.Text(locales.TemplatesSaveAsTitle()).Style(s.FontSize(20), s.FontWeight(600))
			ui.Field(locales.TemplatesName(), func() {
				ui.TextInput(cm.templateName).Key("template-name").AutoFocus().Label(locales.TemplatesName())
			})
			ui.Show(exists, func() { kit.Muted(locales.TemplatesReplaceNote()) })
			ui.Show(func() bool { return cm.templateErr.Get() != "" }, func() {
				ui.Text(cm.templateErr).Style(s.TextColor(s.Palette.Danger)).Selectable()
			})
			ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
				kit.Button(locales.Cancel()).OnClick(func() { cm.naming.Set(false) })
				label := func() string {
					if exists() {
						return locales.TemplatesReplace()
					}
					return locales.Save()
				}
				ui.PrimaryButton(label).Key("save-template").Disabled(func() bool { return name() == "" }).OnClick(func() {
					a.saveTemplate(cm, strings.TrimSpace(cm.templateName.Peek()))
				})
			})
		})
	})
}

func (a *App) saveTemplate(cm *composer, name string) {
	a.templates.Put(config.Template{Name: name, Subject: strings.TrimSpace(cm.subject.Peek()), HTML: templateHTML(cm)})
	if err := a.templates.Save(); err != nil {
		cm.templateErr.Set(locales.CouldNotSave(err.Error()))
		return
	}
	cm.naming.Set(false)
	cm.templateErr.Set("")
	a.toast(func() ui.Toast { return ui.Toast{Title: locales.TemplatesSaved(name), Type: "success"} })
}

// templateSettings lists the templates, to delete them.
func (a *App) templateSettings() {
	list := ui.NewSignalFunc(slices.Clone(a.templates.List), nil)
	ui.Show(func() bool { return len(list.Get()) > 0 }, func() {
		kit.Heading(locales.TemplatesTemplates())
		kit.Panel(func() {
			ui.For(list, func(tp config.Template) string { return tp.Name }, func(tp config.Template) {
				detail := tp.Subject
				if detail == tp.Name {
					detail = ""
				}
				kit.SettingRow(tp.Name, detail, func() {
					kit.Button(locales.Delete()).Key("delete").OnClick(func() {
						a.templates.Remove(tp.Name)
						if err := a.templates.Save(); err != nil {
							a.fail(func() string { return locales.CouldNotSave(err.Error()) })
						}
						list.Set(slices.Clone(a.templates.List))
					})
				}).Key(tp.Name)
			})
		})
	})
}
