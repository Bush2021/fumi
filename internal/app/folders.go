package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// folderForm is the dialog that names a new mailbox, or one renamed.
type folderForm struct {
	open    *ui.Signal[bool]
	account string
	parent  int64         // where a new one goes, 0 for the top
	box     store.Mailbox // the one renamed, none for a new one
	name    *ui.Signal[string]
	busy    *ui.Signal[bool]
	err     *ui.Signal[string]
}

func (f *folderForm) init() {
	if f.open == nil {
		f.open, f.name, f.busy, f.err = ui.NewSignal(false), ui.NewSignal(""), ui.NewSignal(false), ui.NewSignal("")
	}
}

// show opens the dialog for a mailbox of an account: a new one in parent,
// or box renamed.
func (f *folderForm) show(account string, parent int64, box store.Mailbox, name string) {
	f.init()
	f.account, f.parent, f.box = account, parent, box
	f.name.Set(name)
	f.busy.Set(false)
	f.err.Set("")
	f.open.Set(true)
}

// folderDeletion is the question a mailbox's delete asks.
type folderDeletion struct {
	open *ui.Signal[bool]
	box  store.Mailbox
}

func (q *folderDeletion) init() {
	if q.open == nil {
		q.open = ui.NewSignal(false)
	}
}

func (a *App) newFolder(account string, parent int64) {
	a.folder.show(account, parent, store.Mailbox{}, "")
}

func (a *App) renameFolder(b store.Mailbox) {
	a.folder.show(b.Account, 0, b, b.Leaf())
}

// folderName checks the name of a mailbox: none of the separators of
// names, which would put it inside another.
func (a *App) folderName(account, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New(locales.FoldersNameEmpty())
	}
	seps := "/"
	for _, b := range a.boxes.Peek()[account] {
		if b.Delim != "" && !strings.Contains(seps, b.Delim) {
			seps += b.Delim
		}
	}
	if i := strings.IndexAny(name, seps); i >= 0 {
		return "", errors.New(locales.FoldersNameSeparator(string([]rune(name[i:])[0])))
	}
	for _, b := range a.boxes.Peek()[account] {
		if b.ID != a.folder.box.ID && strings.EqualFold(b.Leaf(), name) && a.parentOf(b) == a.folderParent() {
			return "", errors.New(locales.FoldersNameTaken(name))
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
	for _, x := range a.boxes.Peek()[b.Account] {
		if x.Name == name {
			return x.ID
		}
	}
	return 0
}

func (a *App) folderDialog() {
	f := &a.folder
	f.init()
	ui.Dialog(f.open, func(ui.Element) {
		acc, _ := a.account(f.account)
		labels := acc.Kind == config.KindGmail
		title := func() string {
			if f.box.ID != 0 {
				return locales.FoldersRenameTitle(mailboxName(f.box))
			}
			if p, ok := a.mailbox(fmt.Sprint("m", f.parent)); ok {
				if labels {
					return locales.FoldersNewLabelInTitle(mailboxName(p))
				}
				return locales.FoldersNewFolderInTitle(mailboxName(p))
			}
			if labels {
				return locales.FoldersNewLabelTitle()
			}
			return locales.FoldersNewFolderTitle()
		}
		label := locales.FoldersCreate()
		if f.box.ID != 0 {
			label = locales.FoldersRename()
		}
		ui.Column().Style(s.Width(400), s.Gap(16)).Children(func() {
			ui.Text(title).Style(dialogTitle)
			ui.TextInput(f.name).Placeholder(locales.FoldersName()).OnSubmit(a.saveFolder).Key("folder-name").AutoFocus().Label(locales.FoldersName()).Disabled(f.busy)
			formError(f.err)
			ui.Row().Style(s.Gap(8), s.Justify(s.End), s.Align(s.Center)).Children(func() {
				ui.Show(f.busy, func() { ui.Spinner() })
				kit.Button(locales.Cancel()).OnClick(func() { f.open.Set(false) })
				ui.PrimaryButton(label).Disabled(f.busy).OnClick(a.saveFolder)
			})
		})
	})
}

func (a *App) saveFolder() {
	f := &a.folder
	if f.busy.Peek() {
		return
	}
	name, err := a.folderName(f.account, f.name.Peek())
	if err != nil {
		f.err.Set(err.Error())
		return
	}
	e := a.engine(f.account)
	if e == nil {
		f.err.Set(locales.FoldersNotConnected())
		return
	}
	f.busy.Set(true)
	f.err.Set("")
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
		a.post(func() {
			f.busy.Set(false)
			if err != nil {
				log.Printf("folder: %v", err)
				f.err.Set(locales.FoldersServerRefused(errorText(err)))
				return
			}
			f.open.Set(false)
			a.reload()
		})
	}()
}

func (a *App) deleteFolder(b store.Mailbox) {
	q := &a.dropping
	q.init()
	q.box = b
	q.open.Set(true)
}

func (a *App) folderDeletionDialog() {
	q := &a.dropping
	q.init()
	// What the question says goes by the kind of the account.
	words := func() (title, detail string) {
		b := q.box
		title, detail = locales.FoldersDeleteFolderTitle(mailboxName(b)), locales.FoldersDeleteFolderDetail()
		if acc, ok := a.account(b.Account); ok {
			switch acc.Kind {
			case config.KindGmail:
				title, detail = locales.FoldersDeleteLabelTitle(mailboxName(b)), locales.FoldersDeleteLabelDetail()
			case config.KindGraph:
				detail = locales.FoldersDeleteOutlookDetail()
			}
		}
		return title, detail
	}
	ui.AlertDialog(q.open, func() string { t, _ := words(); return t }, func() string { _, d := words(); return d },
		ui.AlertButton{Label: locales.Cancel()},
		ui.AlertButton{Label: locales.Delete(), OnClick: func() { a.dropFolder(q.box) }})
}

// dropFolder deletes a mailbox on its server.
func (a *App) dropFolder(b store.Mailbox) {
	e := a.engine(b.Account)
	if e == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		err := e.DeleteMailbox(ctx, b.ID)
		a.post(func() {
			if err != nil {
				log.Printf("folder: %v", err)
				a.fail(func() string { return locales.FoldersDeleteFailed(mailboxName(b), errorText(err)) })
				return
			}
			a.reload()
		})
	}()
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
func (a *App) dropTarget(item ui.Element, mailbox int64) {
	over := ui.NewSignal(false)
	item.Style(s.When(over.Get, s.Background(s.Palette.Accent.Alpha(.18))))
	item.OnDragOver(func(d threadDrag, in bool) { over.Set(in && a.canDrop(d, mailbox)) })
	item.OnDrop(func(d threadDrag, _ ui.Point) {
		over.Set(false)
		if a.canDrop(d, mailbox) {
			a.act(verbMove, d.threads, mailbox)
		}
	})
}

func (a *App) canDrop(d threadDrag, mailbox int64) bool {
	b, ok := a.boxByID(mailbox)
	g := a.groups(d.threads)
	return ok && !b.NoSelect && len(g) == 1 && g[0].account == b.Account && g[0].mailbox != b.ID
}

// boxByID returns a mailbox of the cache, as last read.
func (a *App) boxByID(id int64) (store.Mailbox, bool) {
	for _, boxes := range a.boxes.Peek() {
		if i := slices.IndexFunc(boxes, func(b store.Mailbox) bool { return b.ID == id }); i >= 0 {
			return boxes[i], true
		}
	}
	return store.Mailbox{}, false
}

// mailboxMenu is the context menu of a mailbox in the sidebar.
func (a *App) mailboxMenu(m *ui.Menu, b store.Mailbox) {
	m.Item(locales.FoldersMarkAllRead()).Disabled(b.Unread == 0 && b.Role != store.RoleInbox).OnClick(func() { a.markMailboxRead(b) })
	m.Separator()
	acc, _ := a.account(b.Account)
	newItem, subItem, deleteItem := locales.FoldersNewFolderItem(), locales.FoldersNewSubfolderItem(), locales.FoldersDeleteFolderItem()
	if acc.Kind == config.KindGmail {
		newItem, subItem, deleteItem = locales.FoldersNewLabelItem(), locales.FoldersNewSublabelItem(), locales.FoldersDeleteLabelItem()
	}
	m.Item(newItem).OnClick(func() { a.newFolder(b.Account, 0) })
	if a.canNest(b) {
		m.Item(subItem).OnClick(func() { a.newFolder(b.Account, b.ID) })
	}
	own := b.Role == "" && !b.NoSelect
	m.Item(locales.FoldersRenameItem()).Disabled(!own).OnClick(func() { a.renameFolder(b) })
	m.Item(deleteItem).Disabled(!own).OnClick(func() { a.deleteFolder(b) })
}
