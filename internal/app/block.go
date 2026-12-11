package app

import (
	"log"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// blocking is the question blocking a sender asks.
type blocking struct {
	open       *ui.Signal[bool]
	addr, name string
}

func (q *blocking) init() {
	if q.open == nil {
		q.open = ui.NewSignal(false)
	}
}

// blocked tells a sender the user blocked.
func (a *App) blocked(addr string) bool {
	return slices.Contains(a.settings.Blocked, strings.ToLower(addr))
}

// own tells an address of the user's accounts.
func (a *App) own(addr string) bool {
	for _, acc := range a.accounts.List {
		for _, id := range acc.Identities() {
			if strings.EqualFold(id.Email, addr) {
				return true
			}
		}
	}
	return false
}

// blockMenu offers to block the sender of a message, or to take the block
// back.
func (a *App) blockMenu(m *ui.Menu, msg store.Message) {
	addr := strings.ToLower(msg.From.Addr)
	if addr == "" || a.own(addr) {
		return
	}
	m.Separator()
	who := msg.From.Label()
	m.Item(locales.RulesForSender(who)).OnClick(func() { a.newRule("from:" + addr) })
	if a.blocked(addr) {
		m.Item(locales.BlockUnblockSender(who)).OnClick(func() {
			a.unblock(addr)
		})
		return
	}
	m.Item(locales.BlockSender(who)).OnClick(func() {
		q := &a.blockQ
		q.init()
		q.addr, q.name = addr, who
		q.open.Set(true)
	})
}

func (a *App) blockDialog() {
	q := &a.blockQ
	q.init()
	ui.AlertDialog(q.open, func() string { return locales.BlockTitle(q.name) }, func() string { return locales.BlockBody(q.addr) },
		ui.AlertButton{Label: locales.Cancel()},
		ui.AlertButton{Label: locales.BlockButton(), OnClick: func() { a.block(q.addr) }})
}

func (a *App) block(addr string) {
	if !a.blocked(addr) {
		a.settings.Blocked = append(a.settings.Blocked, addr)
		a.saveSettings()
	}
	// The mail the cache has of the sender goes too.
	a.blockedUpTo.Store(0)
	a.reload()
}

func (a *App) unblock(addr string) {
	a.settings.Blocked = slices.DeleteFunc(slices.Clone(a.settings.Blocked), func(s string) bool { return s == addr })
	a.saveSettings()
}

// blockedSettings lists the senders blocked.
func (a *App) blockedSettings() {
	blocked := func() []string {
		loc := i18n.Locale()
		return slices.SortedStableFunc(slices.Values(a.shownSettings.Get().Blocked), func(x, y string) int { return compareNames(loc, x, y) })
	}
	ui.Show(func() bool { return len(blocked()) > 0 }, func() {
		kit.Heading(locales.BlockListTitle())
		kit.Panel(func() {
			ui.For(blocked, func(addr string) string { return addr }, func(addr string) {
				kit.SettingRow(addr, "", func() {
					kit.Button(locales.BlockUnblock()).Key("unblock").OnClick(func() { a.unblock(addr) })
				}).Key(addr)
			})
		})
	})
}

// moveBlocked moves to the junk the mail of blocked senders the cache got
// since it last looked.
func (a *App) moveBlocked(blocked []string, boxes map[string][]store.Mailbox, engines map[string]backend.Engine) {
	if len(blocked) == 0 {
		return
	}
	a.passMu.Lock()
	defer a.passMu.Unlock()
	last, err := a.store.LastMessage()
	if err != nil {
		log.Printf("block: %v", err)
		return
	}
	found, err := a.store.FromSenders(a.blockedUpTo.Load(), blocked)
	if err != nil {
		log.Printf("block: %v", err)
		return
	}
	a.blockedUpTo.Store(last)
	now := time.Now()
	for account, ids := range found {
		i := slices.IndexFunc(boxes[account], func(b store.Mailbox) bool { return b.Role == store.RoleJunk && !b.NoSelect })
		if i < 0 {
			continue
		}
		ops := make([]store.Op, len(ids))
		for j, id := range ids {
			ops[j] = store.Op{Message: id, Kind: store.OpMove, Dest: boxes[account][i].ID, Due: now}
		}
		if _, err := a.store.Enqueue(account, ops); err != nil {
			log.Printf("block: %v", err)
			continue
		}
		if e := engines[account]; e != nil {
			e.Kick()
		}
	}
}
