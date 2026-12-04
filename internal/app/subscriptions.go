package app

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/caldav"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/webcal"
	"github.com/Bush2021/fumi/locales"
)

// A subscription is a calendar read from an address, as Outlook's
// "Subscribe from web" and Apple Calendar's subscriptions are: of no
// account, read only, checked for changes now and then.

// subscriptionForm is the dialog that subscribes to a calendar.
type subscriptionForm struct {
	open          bool
	address, name string
	busy          bool
	err           string
	run           int // which subscribe the answer is for
	cancel        context.CancelFunc
}

// unsubscribing is the question a subscription's removal asks.
type unsubscribing struct {
	open bool
	sub  config.Subscription
}

func (a *App) subscriptionCache(id string) string {
	return filepath.Join(a.cacheDir, "calendars", "subscription-"+id+".json")
}

// startSubscription starts, or starts again, the engine of a subscription,
// from start, the calendar just read, or else from its cache.
func (a *App) startSubscription(sub config.Subscription, start *webcal.Snapshot) {
	a.stopSubscription(sub.ID)
	ctx, cancel := context.WithCancel(context.Background())
	r := &calRunning{cancel: cancel, done: make(chan struct{})}
	key := sub.SecretKey()
	e := webcal.New(webcal.Config{
		Label: sub.ID,
		Address: func() (string, error) {
			b, err := a.secrets.Get(key)
			return string(b), err
		},
		HTTP:   a.http,
		Cache:  a.subscriptionCache(sub.ID),
		Start:  start,
		Status: func(s backend.Status) { a.update(func() { r.status = s }) },
		Changed: func(f webcal.Feed) {
			a.update(func() {
				r.cals = []caldav.Calendar{{Name: f.Name, ReadOnly: true, Events: f.Events}}
				a.cal.version++
			})
		},
	})
	r.engine = e
	a.feeds[sub.ID] = r
	go func() {
		defer close(r.done)
		e.Run(ctx)
	}()
}

func (a *App) stopSubscription(id string) {
	if r, ok := a.feeds[id]; ok {
		r.cancel()
		delete(a.feeds, id)
		a.cal.version++
	}
}

// subscriptionName is the user's name for a subscription, or else the
// calendar's own.
func (a *App) subscriptionName(sub config.Subscription) string {
	if sub.Name != "" {
		return sub.Name
	}
	if r := a.feeds[sub.ID]; r != nil && len(r.cals) > 0 && r.cals[0].Name != "" {
		return r.cals[0].Name
	}
	return locales.CalendarUnnamed()
}

// nextCalendarColor is the first of config.Colors no account or subscription
// has, so that a new calendar stands apart.
func (a *App) nextCalendarColor() string {
	used := func(col string) bool {
		return slices.ContainsFunc(a.accounts.List, func(acc config.Account) bool { return strings.EqualFold(acc.Color, col) }) ||
			slices.ContainsFunc(a.settings.Subscriptions, func(s config.Subscription) bool { return strings.EqualFold(s.Color, col) })
	}
	for _, col := range config.Colors {
		if !used(col) {
			return col
		}
	}
	return config.Colors[len(a.settings.Subscriptions)%len(config.Colors)]
}

func (a *App) openSubscribe() {
	// A new run, so that what a closed dialog asked lands nowhere.
	a.subForm = subscriptionForm{open: true, run: a.subForm.run + 1}
}

func (a *App) subscriptionDialog(c *ui.Context) {
	f := &a.subForm
	if !f.open {
		return
	}
	t := c.Theme()
	ui.Modal(c, &f.open, func() {
		ui.Column(c).Width(440).Gap(16).Children(func() {
			ui.Text(c, locales.SubscribeTitle()).FontSize(20).FontWeight(600)
			// A text input takes Enter for itself, which Submitted tells.
			var entered bool
			ui.Column(c).Gap(12).Children(func() {
				ui.Field(c, locales.SubscribeAddress(), func() {
					entered = ui.TextInput(c.Key("subscribe-address"), &f.address).AutoFocus().Placeholder("https://example.com/calendar.ics").Disabled(f.busy).Submitted()
				})
				ui.Field(c, locales.SubscribeName(), func() {
					entered = ui.TextInput(c.Key("subscribe-name"), &f.name).Placeholder(locales.SubscribeNameHint()).Disabled(f.busy).Submitted() || entered
				})
			})
			if f.err != "" {
				ui.Text(c, f.err).TextColor(t.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if f.busy {
					ui.Spinner(c)
				}
				if kit.Button(c, locales.Cancel()).Clicked() {
					f.open = false
				}
				ready := !f.busy && strings.TrimSpace(f.address) != ""
				if ui.PrimaryButton(c, locales.SubscribeButton()).Disabled(!ready).Clicked() || ((entered || c.Shortcut(0, ui.KeyEnter)) && ready) {
					a.subscribe()
				}
			})
		})
	})
	if !f.open && f.cancel != nil {
		f.cancel()
		f.cancel, f.busy = nil, false
	}
}

// subscribe reads the calendar at the dialog's address, to tell at once
// whether it is one, and keeps the subscription.
func (a *App) subscribe() {
	f := &a.subForm
	address, err := webcal.Normalize(f.address)
	if err != nil {
		f.err = locales.SubscribeAddressInvalid()
		return
	}
	name := strings.TrimSpace(f.name)
	f.run++
	run := f.run
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	f.busy, f.err, f.cancel = true, "", cancel
	client := a.http
	go func() {
		defer cancel()
		snap, _, err := webcal.Fetch(ctx, client, address, nil)
		a.update(func() {
			if !f.open || f.run != run {
				return
			}
			f.busy, f.cancel = false, nil
			if err != nil {
				log.Printf("subscribe: %v", err)
				f.err = subscribeError(err)
				return
			}
			sub := config.NewSubscription(name, a.nextCalendarColor())
			if err := a.secrets.Set(sub.SecretKey(), []byte(address)); err != nil {
				f.err = locales.SubscribeAddressNotSaved(err.Error())
				return
			}
			a.settings.Subscriptions = append(a.settings.Subscriptions, sub)
			if err := a.settings.Save(); err != nil {
				a.settings.Subscriptions = a.settings.Subscriptions[:len(a.settings.Subscriptions)-1]
				a.secrets.Delete(sub.SecretKey())
				f.err = locales.CouldNotSave(err.Error())
				return
			}
			f.open = false
			// The engine starts from what was just read, and asks again
			// only after its interval.
			a.startSubscription(sub, snap)
		})
	}()
}

// subscribeError says why an address gave no calendar.
func subscribeError(err error) string {
	if s := feedProblem(err); s != "" {
		return s
	}
	return locales.SubscribeFailed(errorText(err))
}

// feedProblem says what is wrong with a subscription's address, or ""
// for an error that says it better itself.
func feedProblem(err error) string {
	if errors.Is(err, webcal.ErrAddress) {
		return locales.SubscribeAddressInvalid()
	}
	if errors.Is(err, webcal.ErrNotCalendar) {
		return locales.SubscribeNotCalendar()
	}
	if se, ok := errors.AsType[*webcal.StatusError](err); ok {
		switch se.Code {
		case http.StatusNotFound, http.StatusGone:
			return locales.SubscribeNotFound()
		case http.StatusUnauthorized, http.StatusForbidden:
			return locales.SubscribeRefused()
		}
	}
	return ""
}

// subscriptionsSide lists the subscriptions on the 日历 page, below the
// accounts' calendars, and leads to subscribing to another.
func (a *App) subscriptionsSide(c *ui.Context) {
	t := c.Theme()
	if len(a.settings.Subscriptions) > 0 {
		ui.Column(c.Key("subscriptions")).Gap(8).Children(func() {
			kit.Muted(c, locales.CalendarSubscriptions())
			for _, sub := range a.settings.Subscriptions {
				r := a.feeds[sub.ID]
				if r == nil {
					continue
				}
				on := !slices.Contains(a.settings.HiddenCalendars, sub.ID)
				ui.Row(c.Key("sub-" + sub.ID)).Gap(8).AlignItems(ui.Center).Children(func() {
					kit.Checkbox(c.Key("show"), &on, a.subscriptionName(sub)).Grow(1).
						OnClick(func() { a.showCalendar(sub.ID, on) }).
						ContextMenu(func(m *ui.Menu) {
							if m.Item(locales.CalendarUnsubscribeItem()).Chosen() {
								a.leaving = unsubscribing{open: true, sub: sub}
							}
						})
					ui.Box(c).Size(10, 10).Radius(5).Background(subscriptionColor(sub))
				})
				a.subscriptionStatus(c, r, t)
			}
		})
	}
	ui.Row(c).Children(func() {
		if kit.Button(c.Key("subscribe"), locales.CalendarSubscribe()).Clicked() {
			a.openSubscribe()
		}
	})
}

func subscriptionColor(sub config.Subscription) ui.Color {
	for _, s := range []string{sub.Color, config.Colors[0]} {
		if hexColor.MatchString(s) {
			return ui.Hex(s)
		}
	}
	return ui.Color{}
}

// subscriptionStatus says, below a subscription, why its calendar did not
// come.
func (a *App) subscriptionStatus(c *ui.Context, r *calRunning, t *ui.Theme) {
	err := r.status.Err
	var text string
	switch {
	case r.status.State == backend.Offline:
		text = locales.CalendarOffline()
	case err != nil:
		if text = feedProblem(err); text == "" {
			text = locales.CalendarSyncFailed(errorText(err))
		}
	case len(r.cals) == 0:
		kit.Muted(c, locales.CalendarLoading())
		return
	default:
		return
	}
	ui.Text(c, text).FontSize(12).TextColor(t.Danger).Selectable()
}

func (a *App) unsubscribeCalendarDialog(c *ui.Context) {
	f := &a.leaving
	if !f.open {
		return
	}
	sub := f.sub
	switch ui.AlertDialog(c, &f.open, locales.CalendarUnsubscribeTitle(a.subscriptionName(sub)), locales.CalendarUnsubscribeDetail(),
		locales.Cancel(), locales.CalendarUnsubscribe()) {
	case 1:
		*f = unsubscribing{}
		a.unsubscribeCalendar(sub.ID)
	case 0, ui.AlertDismissed:
		*f = unsubscribing{}
	}
}

// unsubscribeCalendar forgets a subscription: its address, its cache and
// whether it was hidden.
func (a *App) unsubscribeCalendar(id string) {
	i := slices.IndexFunc(a.settings.Subscriptions, func(s config.Subscription) bool { return s.ID == id })
	if i < 0 {
		return
	}
	sub := a.settings.Subscriptions[i]
	r := a.feeds[id]
	a.stopSubscription(id)
	a.settings.Subscriptions = slices.Delete(a.settings.Subscriptions, i, i+1)
	a.settings.HiddenCalendars = slices.DeleteFunc(a.settings.HiddenCalendars, func(k string) bool { return k == id })
	a.saveSettings()
	if err := a.secrets.Delete(sub.SecretKey()); err != nil {
		log.Printf("subscription %s: %v", id, err)
	}
	// The engine may be writing the cache: it goes once the engine ends.
	cache := a.subscriptionCache(id)
	go func() {
		if r != nil {
			<-r.done
		}
		os.Remove(cache)
	}()
}
