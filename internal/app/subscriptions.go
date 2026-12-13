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
	"github.com/egoist/mygo/style"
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
	open          *ui.Signal[bool]
	address, name *ui.Signal[string]
	busy          *ui.Signal[bool]
	err           *ui.Signal[string]
	run           int // which subscribe the answer is for
	cancel        context.CancelFunc
}

// ready makes the dialog's state the first time it is asked for.
func (f *subscriptionForm) ready() *subscriptionForm {
	if f.open == nil {
		f.open, f.busy = ui.NewSignal(false), ui.NewSignal(false)
		f.address, f.name, f.err = ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	}
	return f
}

// unsubscribing is the question a subscription's removal asks.
type unsubscribing struct {
	open *ui.Signal[bool]
	sub  config.Subscription
}

// ready makes the question's state the first time it is asked for.
func (f *unsubscribing) ready() *unsubscribing {
	if f.open == nil {
		f.open = ui.NewSignal(false)
	}
	return f
}

func (a *App) subscriptionCache(id string) string {
	return filepath.Join(a.cacheDir, "calendars", "subscription-"+id+".json")
}

// startSubscription starts, or starts again, the engine of a subscription,
// from start, the calendar just read, or else from its cache.
func (a *App) startSubscription(sub config.Subscription, start *webcal.Snapshot) {
	a.stopSubscription(sub.ID)
	ctx, cancel := context.WithCancel(context.Background())
	r := newCalRunning(cancel)
	r.done = make(chan struct{})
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
		Status: func(s backend.Status) { a.post(func() { r.status.Set(s) }) },
		Changed: func(f webcal.Feed) {
			a.post(func() { r.cals.Set([]caldav.Calendar{{Name: f.Name, ReadOnly: true, Events: f.Events}}) })
		},
	})
	r.engine = e
	a.feeds[sub.ID] = r
	a.cal.changed()
	go func() {
		defer close(r.done)
		e.Run(ctx)
	}()
}

func (a *App) stopSubscription(id string) {
	if r, ok := a.feeds[id]; ok {
		r.cancel()
		delete(a.feeds, id)
		a.cal.changed()
	}
}

// subscriptionName is the user's name for a subscription, or else the
// calendar's own.
func (a *App) subscriptionName(sub config.Subscription) string {
	if sub.Name != "" {
		return sub.Name
	}
	if r := a.feeds[sub.ID]; r != nil {
		if cals := r.cals.Get(); len(cals) > 0 && cals[0].Name != "" {
			return cals[0].Name
		}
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
	f := a.subForm.ready()
	// A new run, so that what a closed dialog asked lands nowhere.
	f.run++
	f.address.Set("")
	f.name.Set("")
	f.busy.Set(false)
	f.err.Set("")
	f.open.Set(true)
}

func (a *App) subscriptionDialog() {
	f := a.subForm.ready()
	ready := func() bool { return !f.busy.Get() && strings.TrimSpace(f.address.Get()) != "" }
	enter := func() {
		if ready() {
			a.subscribe()
		}
	}
	ui.Dialog(f.open, func(ui.Element) {
		// A text input takes Enter for itself, which OnSubmit tells.
		ui.Shortcut(0, ui.KeyEnter, enter)
		ui.Column().Style(style.Width(440), style.Gap(16)).Children(func() {
			ui.Text(locales.SubscribeTitle()).Style(style.FontSize(20), style.FontWeight(600))
			ui.Column().Style(style.Gap(12)).Children(func() {
				ui.Field(locales.SubscribeAddress(), func() {
					ui.TextInput(f.address).Keyboard(ui.KeyboardURL).Placeholder("https://example.com/calendar.ics").OnSubmit(enter).Key("subscribe-address").AutoFocus().Disabled(f.busy)
				})
				ui.Field(locales.SubscribeName(), func() {
					ui.TextInput(f.name).Placeholder(locales.SubscribeNameHint()).OnSubmit(enter).Key("subscribe-name").Disabled(f.busy)
				})
			})
			ui.Show(func() bool { return f.err.Get() != "" }, func() {
				ui.Text(f.err).Style(style.TextColor(style.Palette.Danger)).Selectable()
			})
			ui.Row().Style(style.Gap(8), style.Justify(style.End), style.Align(style.Center)).Children(func() {
				ui.Show(f.busy, func() { ui.Spinner() })
				kit.Button(locales.Cancel()).OnClick(func() { f.open.Set(false) })
				ui.PrimaryButton(locales.SubscribeButton()).Disabled(func() bool { return !ready() }).OnClick(a.subscribe)
			})
		})
	})
	ui.Watch(f.open.Get, func(open, _ bool) {
		if !open && f.cancel != nil {
			f.cancel()
			f.cancel = nil
			f.busy.Set(false)
		}
	})
}

// subscribe reads the calendar at the dialog's address, to tell at once
// whether it is one, and keeps the subscription.
func (a *App) subscribe() {
	f := a.subForm.ready()
	address, err := webcal.Normalize(f.address.Peek())
	if err != nil {
		f.err.Set(locales.SubscribeAddressInvalid())
		return
	}
	name := strings.TrimSpace(f.name.Peek())
	f.run++
	run := f.run
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	f.busy.Set(true)
	f.err.Set("")
	f.cancel = cancel
	client := a.http
	go func() {
		defer cancel()
		snap, _, err := webcal.Fetch(ctx, client, address, nil)
		a.post(func() {
			if !f.open.Peek() || f.run != run {
				return
			}
			f.busy.Set(false)
			f.cancel = nil
			if err != nil {
				log.Printf("subscribe: %v", err)
				f.err.Set(subscribeError(err))
				return
			}
			sub := config.NewSubscription(name, a.nextCalendarColor())
			if err := a.secrets.Set(sub.SecretKey(), []byte(address)); err != nil {
				f.err.Set(locales.SubscribeAddressNotSaved(err.Error()))
				return
			}
			a.settings.Subscriptions = append(a.settings.Subscriptions, sub)
			if err := a.settings.Save(); err != nil {
				a.settings.Subscriptions = a.settings.Subscriptions[:len(a.settings.Subscriptions)-1]
				a.secrets.Delete(sub.SecretKey())
				f.err.Set(locales.CouldNotSave(err.Error()))
				return
			}
			a.shownSettings.Notify()
			f.open.Set(false)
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

// subscriptionRow is a subscription, as the side lists it.
type subscriptionRow struct {
	sub config.Subscription
	r   *calRunning
}

func (a *App) subscriptionRows() []subscriptionRow {
	a.cal.version.Get()
	var out []subscriptionRow
	for _, sub := range a.shownSettings.Get().Subscriptions {
		if r := a.feeds[sub.ID]; r != nil {
			out = append(out, subscriptionRow{sub, r})
		}
	}
	return out
}

// subscriptionsSide lists the subscriptions on the 日历 page, below the
// accounts' calendars, and leads to subscribing to another.
func (a *App) subscriptionsSide() {
	ui.Show(func() bool { return len(a.shownSettings.Get().Subscriptions) > 0 }, func() {
		ui.Column().Key("subscriptions").Style(style.Gap(8)).Children(func() {
			kit.Muted(locales.CalendarSubscriptions())
			ui.For(a.subscriptionRows, func(row subscriptionRow) *calRunning { return row.r }, func(row subscriptionRow) {
				sub, r := row.sub, row.r
				// The calendar's own name comes with it.
				ui.DynamicOn(func() string { return a.subscriptionName(sub) }, func(name string) {
					on := ui.NewSignal(!slices.Contains(a.settings.HiddenCalendars, sub.ID))
					ui.Row().Key("sub-"+sub.ID).Style(style.Gap(8), style.Align(style.Center)).Children(func() {
						kit.Checkbox(on, name).Key("show").Style(style.Grow(1)).
							OnChange(func() { a.showCalendar(sub.ID, on.Peek()) }).
							ContextMenu(func(m *ui.Menu) {
								m.Item(locales.CalendarUnsubscribeItem()).OnClick(func() {
									f := a.leaving.ready()
									f.sub = sub
									f.open.Set(true)
								})
							})
						ui.Box().Style(style.Width(10), style.Height(10), style.Radius(5), style.NoShrink(true), style.Background(subscriptionColor(sub)))
					})
				})
				a.subscriptionStatus(r)
			})
		})
	})
	ui.Row().Children(func() {
		kit.Button(locales.CalendarSubscribe()).Key("subscribe").OnClick(a.openSubscribe)
	})
}

func subscriptionColor(sub config.Subscription) style.Color {
	for _, s := range []string{sub.Color, config.Colors[0]} {
		if hexColor.MatchString(s) {
			return style.Hex(s)
		}
	}
	return style.Color{}
}

// subscriptionStatus says, below a subscription, why its calendar did not
// come.
func (a *App) subscriptionStatus(r *calRunning) {
	ui.DynamicOn(func() calStatus { return subscriptionStatusOf(r.status.Get(), len(r.cals.Get())) }, func(st calStatus) {
		switch {
		case st.loading:
			kit.Muted(locales.CalendarLoading())
		case st.text != "":
			ui.Text(st.text).Style(style.FontSize(12), style.TextColor(style.Palette.Danger)).Selectable()
		}
	})
}

func subscriptionStatusOf(st backend.Status, cals int) calStatus {
	switch err := st.Err; {
	case st.State == backend.Offline:
		return calStatus{text: locales.CalendarOffline()}
	case err != nil:
		if text := feedProblem(err); text != "" {
			return calStatus{text: text}
		}
		return calStatus{text: locales.CalendarSyncFailed(errorText(err))}
	case cals == 0:
		return calStatus{loading: true}
	}
	return calStatus{}
}

func (a *App) unsubscribeCalendarDialog() {
	f := a.leaving.ready()
	ui.AlertDialog(f.open, func() string { return locales.CalendarUnsubscribeTitle(a.subscriptionName(f.sub)) }, locales.CalendarUnsubscribeDetail(),
		ui.AlertButton{Label: locales.Cancel()},
		ui.AlertButton{Label: locales.CalendarUnsubscribe(), OnClick: func() { a.unsubscribeCalendar(f.sub.ID) }})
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
