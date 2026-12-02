package app

import (
	"slices"
	"strings"
	"unicode/utf8"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"

	"github.com/Bush2021/fumi/internal/config"
)

// templateButton offers the templates to write from, and to keep what the
// composer holds as one.
func (a *App) templateButton(c *ui.Context, cm *composer) {
	kit.IconButton(c, "templates", iconTemplate, "模板", "模板").Menu(func(m *ui.Menu) {
		for _, tp := range a.templates.List {
			if m.Item(tp.Name).Chosen() {
				a.useTemplate(cm, tp)
			}
		}
		if len(a.templates.List) > 0 {
			m.Separator()
		}
		if m.Item("存为模板…").Chosen() {
			cm.templateName = strings.TrimSpace(cm.subject)
			cm.naming = true
		}
	})
}

// useTemplate puts a template's text where the caret is, and its subject
// in a composer without one.
func (a *App) useTemplate(cm *composer, tp config.Template) {
	if strings.TrimSpace(cm.subject) == "" {
		cm.subject = tp.Subject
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

func (a *App) templateDialog(c *ui.Context, cm *composer) {
	if !cm.naming {
		return
	}
	t := c.Theme()
	ui.Modal(c, &cm.naming, func() {
		ui.Column(c).Width(400).Gap(14).Children(func() {
			ui.Text(c, "存为模板").FontSize(20).FontWeight(600)
			ui.Field(c, "名称", func() {
				ui.TextInput(c.Key("template-name"), &cm.templateName).AutoFocus().Label("名称")
			})
			name := strings.TrimSpace(cm.templateName)
			exists := slices.ContainsFunc(a.templates.List, func(tp config.Template) bool { return tp.Name == name })
			if exists {
				kit.Muted(c, "会替换同名的模板。")
			}
			if cm.templateErr != "" {
				ui.Text(c, cm.templateErr).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if kit.Button(c, "取消").Clicked() {
					cm.naming = false
				}
				label := "保存"
				if exists {
					label = "替换"
				}
				if ui.PrimaryButton(c.Key("save-template"), label).Disabled(name == "").Clicked() {
					a.saveTemplate(cm, name)
				}
			})
		})
	})
}

func (a *App) saveTemplate(cm *composer, name string) {
	a.templates.Put(config.Template{Name: name, Subject: strings.TrimSpace(cm.subject), HTML: templateHTML(cm)})
	if err := a.templates.Save(); err != nil {
		cm.templateErr = "没能保存：" + err.Error()
		return
	}
	cm.naming, cm.templateErr = false, ""
	a.toasts = append(a.toasts, ui.Toast{Title: "已存为模板“" + name + "”", Type: "success"})
}

// templateSettings lists the templates, to delete them.
func (a *App) templateSettings(c *ui.Context) {
	if len(a.templates.List) == 0 {
		return
	}
	kit.Heading(c, "模板")
	kit.Panel(c, func() {
		for _, tp := range a.templates.List {
			detail := tp.Subject
			if detail == tp.Name {
				detail = ""
			}
			kit.SettingRow(c.Key(tp.Name), tp.Name, detail, func() {
				if kit.Button(c.Key("delete"), "删除").Clicked() {
					a.templates.Remove(tp.Name)
					if err := a.templates.Save(); err != nil {
						a.notice = "没能保存：" + err.Error()
					}
				}
			})
		}
	})
}
