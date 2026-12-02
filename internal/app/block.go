package app

import (
	"log"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/store"
)

// blocking is the question blocking a sender asks.
type blocking struct {
	open       bool
	addr, name string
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
	if a.blocked(addr) {
		if m.Item("取消屏蔽 " + who).Chosen() {
			a.unblock(addr)
		}
		return
	}
	if m.Item("屏蔽 " + who + "…").Chosen() {
		a.blockQ = blocking{open: true, addr: addr, name: who}
	}
}

func (a *App) blockDialog(c *ui.Context) {
	f := &a.blockQ
	if !f.open {
		return
	}
	switch ui.AlertDialog(c, &f.open, "屏蔽 "+f.name+"？", "来自 "+f.addr+" 的邮件会移到垃圾邮件，已有的也一起移过去。可以在设置里取消屏蔽。", "取消", "屏蔽") {
	case 1:
		addr := f.addr
		*f = blocking{}
		a.block(addr)
	case 0, ui.AlertDismissed:
		*f = blocking{}
	}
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
func (a *App) blockedSettings(c *ui.Context) {
	if len(a.settings.Blocked) == 0 {
		return
	}
	kit.Heading(c, "已屏蔽的发件人")
	kit.Panel(c, func() {
		for _, addr := range a.settings.Blocked {
			kit.SettingRow(c.Key(addr), addr, "", func() {
				if kit.Button(c.Key("unblock"), "取消屏蔽").Clicked() {
					a.unblock(addr)
				}
			})
		}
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
