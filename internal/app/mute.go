package app

import (
	"log"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// muteOf makes the mutes of the messages of targets, by account.
func muteOf(account string, targets []store.Target, at time.Time) []config.Mute {
	var ids []string
	for _, t := range targets {
		if t.MessageID != "" && !slices.Contains(ids, t.MessageID) {
			ids = append(ids, t.MessageID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return []config.Mute{{Account: account, MessageIDs: ids, At: at}}
}

// mutedBy returns the mutes that hold any of msgs.
func mutedBy(mutes []config.Mute, msgs []store.Message) []config.Mute {
	var out []config.Mute
	for _, m := range mutes {
		if slices.ContainsFunc(msgs, func(msg store.Message) bool {
			return msg.Account == m.Account && msg.MessageID != "" && slices.Contains(m.MessageIDs, msg.MessageID)
		}) {
			out = append(out, m)
		}
	}
	return out
}

// unmute forgets the mutes of the thread open.
func (a *App) unmute() {
	drop := mutedBy(a.settings.Muted, a.rd().msgs.Peek())
	a.settings.Muted = slices.DeleteFunc(slices.Clone(a.settings.Muted), func(m config.Mute) bool {
		return slices.ContainsFunc(drop, func(d config.Mute) bool { return sameMute(d, m) })
	})
	a.saveSettings()
}

func sameMute(x, y config.Mute) bool {
	return x.Account == y.Account && x.At.Equal(y.At) && slices.Equal(x.MessageIDs, y.MessageIDs)
}

// mutedBar tells that the thread open is muted, and takes the mute back.
func (a *App) mutedBar() {
	r := a.rd()
	muted := func() bool { return len(mutedBy(a.shownSettings.Get().Muted, r.msgs.Get())) > 0 }
	ui.Show(muted, func() {
		ui.Row().Key("muted").Style(s.Padding(8, 12), s.Gap(10), s.Align(s.Center), s.Radius(6), s.Margin(0, 0, 8, 0),
			s.Background(s.Palette.SurfaceHover)).Children(func() {
			ui.Icon(iconBellOff).Style(rowIcon, s.TextColor(s.Palette.TextMuted))
			ui.Text(locales.MuteNote()).Style(s.Grow(1), s.MinWidth(0), s.TextColor(s.Palette.Text))
			kit.Button(locales.Unmute()).Key("unmute").OnClick(a.unmute)
		})
	})
}

// muteState is what the passes off the main thread need of the mutes.
type muteState struct {
	mutes []config.Mute
	mine  map[string]bool // the user's addresses
}

func (a *App) mutes() muteState { return muteState{slices.Clone(a.settings.Muted), a.ownAddresses()} }

// toMeAlone tells mail sent to the user alone, which a mute lets in.
func toMeAlone(r store.Recipients, mine map[string]bool) bool {
	return len(r.To) == 1 && len(r.Cc) == 0 && mine[strings.ToLower(r.To[0].Addr)]
}

// mutedMail returns the messages the cache added after the message after
// that mutes keep out of the inbox, by account. It runs off the main
// thread.
func (a *App) mutedMail(st muteState, after int64) map[string][]store.Follower {
	out := map[string][]store.Follower{}
	for _, m := range st.mutes {
		got, err := a.store.Following(m.Account, after, m.At, m.MessageIDs)
		if err != nil {
			log.Printf("mute: %v", err)
			continue
		}
		for _, f := range got {
			if !toMeAlone(f.Recipients, st.mine) {
				out[m.Account] = append(out[m.Account], f)
			}
		}
	}
	return out
}

// moveMuted archives the mail of muted threads that came to the inbox
// since it last looked. It runs off the main thread.
func (a *App) moveMuted(st muteState, boxes map[string][]store.Mailbox, engines map[string]backend.Engine) {
	if len(st.mutes) == 0 {
		return
	}
	a.passMu.Lock()
	defer a.passMu.Unlock()
	last, err := a.store.LastMessage()
	if err != nil {
		log.Printf("mute: %v", err)
		return
	}
	found := a.mutedMail(st, a.mutedUpTo.Load())
	a.mutedUpTo.Store(last)
	now := time.Now()
	for account, fs := range found {
		dest, ok := archiveBoxOf(boxes[account])
		if !ok {
			continue
		}
		var ops []store.Op
		for _, f := range fs {
			if f.Role == store.RoleInbox {
				ops = append(ops, store.Op{Message: f.ID, Kind: store.OpMove, Dest: dest.ID, Due: now})
			}
		}
		if len(ops) == 0 {
			continue
		}
		if _, err := a.store.Enqueue(account, ops); err != nil {
			log.Printf("mute: %v", err)
			continue
		}
		if e := engines[account]; e != nil {
			e.Kick()
		}
	}
}

// archiveBoxOf is archiveBox of an account's mailboxes.
func archiveBoxOf(boxes []store.Mailbox) (store.Mailbox, bool) {
	for _, role := range []string{store.RoleArchive, store.RoleAll} {
		if i := slices.IndexFunc(boxes, func(b store.Mailbox) bool { return b.Role == role && !b.NoSelect }); i >= 0 {
			return boxes[i], true
		}
	}
	return store.Mailbox{}, false
}
