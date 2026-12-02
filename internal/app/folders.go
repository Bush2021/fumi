package app

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	kit "github.com/Bush2021/mygo-kit"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
)

// folderForm is the dialog that names a new mailbox, or one renamed.
type folderForm struct {
	open    bool
	account string
	parent  int64         // where a new one goes, 0 for the top
	box     store.Mailbox // the one renamed, none for a new one
	name    string
	busy    bool
	err     string
}

// folderDeletion is the question a mailbox's delete asks.
type folderDeletion struct {
	open bool
	box  store.Mailbox
}

func (a *App) newFolder(account string, parent int64) {
	a.folder = folderForm{open: true, account: account, parent: parent}
}

func (a *App) renameFolder(b store.Mailbox) {
	a.folder = folderForm{open: true, account: b.Account, box: b, name: b.Leaf()}
}

// folderName checks the name of a mailbox: none of the separators of
// names, which would put it inside another.
func (a *App) folderName(account, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("还没有名字。")
	}
	seps := "/"
	for _, b := range a.boxes[account] {
		if b.Delim != "" && !strings.Contains(seps, b.Delim) {
			seps += b.Delim
		}
	}
	if i := strings.IndexAny(name, seps); i >= 0 {
		return "", fmt.Errorf("名字里不能有“%c”。", name[i])
	}
	for _, b := range a.boxes[account] {
		if b.ID != a.folder.box.ID && strings.EqualFold(b.Leaf(), name) && a.parentOf(b) == a.folderParent() {
			return "", fmt.Errorf("这里已经有“%s”了。", name)
		}
	}
	return name, nil
}

// folderParent is the mailbox the dialog's mailbox is in, 0 at the top.
func (a *App) folderParent() int64 {
	if a.folder.box.ID != 0 {
		return a.parentOf(a.folder.box)
	}
	return a.folder.parent
}

// parentOf returns the mailbox a mailbox is in, 0 at the top.
func (a *App) parentOf(b store.Mailbox) int64 {
	if b.Delim == "" || b.Depth() == 0 {
		return 0
	}
	name := b.Name[:len(b.Name)-len(b.Leaf())-len(b.Delim)]
	for _, x := range a.boxes[b.Account] {
		if x.Name == name {
			return x.ID
		}
	}
	return 0
}

func (a *App) folderDialog(c *ui.Context) {
	f := &a.folder
	if !f.open {
		return
	}
	t := c.Theme()
	title := "新建文件夹"
	if f.box.ID != 0 {
		title = "重命名“" + mailboxName(f.box) + "”"
	} else if p, ok := a.mailbox(fmt.Sprint("m", f.parent)); ok {
		title = "在“" + mailboxName(p) + "”里新建文件夹"
	}
	if acc, ok := a.account(f.account); ok && acc.Kind == config.KindGmail {
		title = strings.Replace(title, "文件夹", "标签", 1)
	}
	ui.Modal(c, &f.open, func() {
		ui.Column(c).Width(400).Gap(16).Children(func() {
			ui.Text(c, title).FontSize(20).FontWeight(600)
			field := ui.TextInput(c.Key("folder-name"), &f.name).AutoFocus().Placeholder("名字").Label("名字").Disabled(f.busy)
			if f.err != "" {
				ui.Text(c, f.err).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if f.busy {
					ui.Spinner(c)
				}
				if kit.Button(c, "取消").Clicked() {
					f.open = false
				}
				label := "新建"
				if f.box.ID != 0 {
					label = "重命名"
				}
				if ui.PrimaryButton(c, label).Disabled(f.busy).Clicked() || field.Submitted() {
					a.saveFolder()
				}
			})
		})
	})
}

func (a *App) saveFolder() {
	f := &a.folder
	if f.busy {
		return
	}
	name, err := a.folderName(f.account, f.name)
	if err != nil {
		f.err = err.Error()
		return
	}
	e := a.engine(f.account)
	if e == nil {
		f.err = "这个账户还没连上。"
		return
	}
	f.busy, f.err = true, ""
	box, parent := f.box, f.parent
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		var err error
		if box.ID != 0 {
			err = e.RenameMailbox(ctx, box.ID, name)
		} else {
			err = e.CreateMailbox(ctx, parent, name)
		}
		a.update(func() {
			f.busy = false
			if err != nil {
				log.Printf("folder: %v", err)
				f.err = "服务器没有答应：" + errorText(err)
				return
			}
			f.open = false
			a.reload()
		})
	}()
}

func (a *App) deleteFolder(b store.Mailbox) {
	a.dropping = folderDeletion{open: true, box: b}
}

func (a *App) folderDeletionDialog(c *ui.Context) {
	f := &a.dropping
	if !f.open {
		return
	}
	b := f.box
	what, detail := "文件夹", "里面的邮件和子文件夹会从服务器上一起删除，不能撤销。"
	if acc, ok := a.account(b.Account); ok {
		switch acc.Kind {
		case config.KindGmail:
			what, detail = "标签", "子标签也会删除。邮件不会删除，还在“所有邮件”和它们的其他标签里。"
		case config.KindGraph:
			detail = "它和里面的邮件会移到“已删除邮件”。"
		}
	}
	switch ui.AlertDialog(c, &f.open, "删除"+what+"“"+mailboxName(b)+"”？", detail, "取消", "删除") {
	case 1:
		*f = folderDeletion{}
		e := a.engine(b.Account)
		if e == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			err := e.DeleteMailbox(ctx, b.ID)
			a.update(func() {
				if err != nil {
					log.Printf("folder: %v", err)
					a.notice = "没能删除“" + mailboxName(b) + "”：" + errorText(err)
					return
				}
				a.reload()
			})
		}()
	case 0, ui.AlertDismissed:
		*f = folderDeletion{}
	}
}

// canNest tells whether a mailbox can hold others: a Gmail label of the
// user's, any folder elsewhere but on a server that keeps no hierarchy.
func (a *App) canNest(b store.Mailbox) bool {
	acc, _ := a.account(b.Account)
	if acc.Kind == config.KindGmail {
		return b.Role == "" && b.Remote != ""
	}
	return b.Delim != "" || acc.Kind == config.KindGraph
}

// threadDrag is threads of the list being dragged, to a mailbox of the
// sidebar.
type threadDrag struct {
	threads []int64
}

// dropTarget makes a mailbox of the sidebar take threads dragged to it:
// those of its account, which it moves there.
func (a *App) dropTarget(c *ui.Context, item ui.Element, b store.Mailbox) {
	if b.NoSelect {
		return
	}
	if d, ok := ui.DragOver[threadDrag](item); ok && a.canDrop(d, b) {
		item.Background(c.Theme().Accent.Alpha(.18))
	}
	if d, ok := ui.Drop[threadDrag](item); ok && a.canDrop(d, b) {
		a.act(verbMove, d.threads, b.ID)
	}
}

func (a *App) canDrop(d threadDrag, b store.Mailbox) bool {
	g := a.groups(d.threads)
	return len(g) == 1 && g[0].account == b.Account && g[0].mailbox != b.ID
}

// mailboxMenu is the context menu of a mailbox in the sidebar.
func (a *App) mailboxMenu(m *ui.Menu, b store.Mailbox, run *func()) {
	if m.Item("全部标为已读").Disabled(b.Unread == 0 && b.Role != store.RoleInbox).Chosen() {
		*run = func() { a.markMailboxRead(b) }
	}
	m.Separator()
	acc, _ := a.account(b.Account)
	folder := "文件夹"
	if acc.Kind == config.KindGmail {
		folder = "标签"
	}
	if m.Item("新建" + folder + "…").Chosen() {
		*run = func() { a.newFolder(b.Account, 0) }
	}
	if a.canNest(b) && m.Item("新建子"+folder+"…").Chosen() {
		*run = func() { a.newFolder(b.Account, b.ID) }
	}
	own := b.Role == "" && !b.NoSelect
	if m.Item("重命名…").Disabled(!own).Chosen() {
		*run = func() { a.renameFolder(b) }
	}
	if m.Item("删除" + folder + "…").Disabled(!own).Chosen() {
		*run = func() { a.deleteFolder(b) }
	}
}
