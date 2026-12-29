// Package app is Fumi's window: the accounts and their mailboxes in the
// sidebar, the threads of the mailbox chosen, and the reader. It runs an
// engine per account that keeps the cache in step with the server, and
// shows what the cache has.
package app

import (
	"context"
	"errors"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bush2021/mygo-kit/desk"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/netproxy"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/discover"
	"github.com/Bush2021/fumi/internal/gmail"
	"github.com/Bush2021/fumi/internal/mailout"
	"github.com/Bush2021/fumi/internal/oauth"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// App is the state of Fumi's window. Its fields belong to the main thread.
type App struct {
	win       *mygo.Window
	store     *store.Store
	accounts  *config.Accounts
	settings  *config.Settings
	templates *config.Templates
	cacheDir  string
	// defaultCache is the cache's folder unless the user chose another.
	defaultCache string
	dataDir      string
	trimKick     chan trimPolicy
	usage        *ui.Signal[cacheUse]
	secrets      config.Secrets
	http         *http.Client

	// shownSettings and shownAccounts follow settings and accounts for the
	// views: saveSettings and saveAccounts tell them of a change.
	shownSettings *ui.Signal[*config.Settings]
	shownAccounts *ui.Signal[*config.Accounts]

	engines   map[string]*running // by account ID
	calendars map[string]*calRunning
	feeds     map[string]*calRunning // the subscriptions', by ID
	cal       calendarPage
	subForm   subscriptionForm
	leaving   unsubscribing
	boxes     *ui.Signal[map[string][]store.Mailbox]
	nav       *ui.Signal[string]          // the sidebar's choice: "m<mailbox ID>", or navSettings
	back      string                      // what Settings leads back to
	open      map[string]*ui.Signal[bool] // the sidebar's sections, by account ID or navAll

	list   threadList
	reader reader
	web    webPool
	apart  []*threadWin // threads open in windows of their own
	form   accountForm
	typed  *ui.Signal[string] // what the search field holds
	// searching cancels the search typing waits to start.
	searching func()
	// suggested are the people the search field offers; lookingUp cancels the
	// lookup of them typing waits to start.
	suggested *ui.Signal[peopleFound]
	lookingUp func()
	// filters are the list's filters the user chose this session, by the
	// sidebar's choice.
	filters map[string]store.ListFilter
	// c is the main window's context while it is open.
	c *ui.Context
	// toasts wait for the window to open; shown are the toasts showing, by
	// ID, each made again when the language changes.
	toasts []func() ui.Toast
	shown  map[string]func() ui.Toast
	toastN int
	// language is the one the user chose in Settings, "" for the system's.
	language string
	// replyNext is a reply asked for a thread not yet open.
	replyNext pendingReply
	starAt    time.Time // when * was typed, which A or N may follow
	goAt      time.Time // when G was typed, which a mailbox's letter may follow

	searchField *ui.TextInputElement
	palette     palette
	confirm     confirmation
	undo        undoable

	outbox    *mailout.Outbox
	outgoing  *ui.Signal[[]mailout.Item] // what the outbox holds, as last read
	sendKick  chan struct{}
	composers *ui.Signal[[]*composer] // those in windows of their own
	// unsent are the composers of the messages in the outbox, by item, to
	// open again if the user takes one back.
	unsent map[string]*composer
	// undoing are the items of the outbox the user may still take back,
	// which the sidebar leaves out.
	undoing   *ui.Set[string]
	inline    *ui.Signal[*composer] // the reply below the thread it answers
	draftsDir string
	servers   serverForm
	sigForm   signatureForm
	idForm    identityForm
	found     *ui.Signal[serverSearch]
	folder    folderForm
	dropping  folderDeletion
	signing   *ui.Signal[string] // the account signing in again
	snoozeQ   snoozing
	// unanswered are the messages sent that no one answered in time.
	unanswered *ui.Signal[[]unanswered]
	wakeTimer  *time.Timer
	// savedOpen is whether the sidebar's saved searches show; savedUnread,
	// the unread threads of each, by query.
	savedOpen   *ui.Signal[bool]
	savedUnread *ui.Signal[map[string]int]
	renaming    searchRenaming
	// passMu keeps one pass at a time of those that move mail by the
	// user's rules, so that the next sees the messages the last hid.
	passMu sync.Mutex
	// blockedUpTo is the last message moveBlocked looked at.
	blockedUpTo atomic.Int64
	// mutedUpTo is the last message moveMuted looked at.
	mutedUpTo atomic.Int64
	// rulesUpTo is the last message applyRules looked at: the mail the
	// cache had as Fumi started was there before.
	rulesUpTo atomic.Int64
	ruleQ     ruleForm

	notifyKick chan struct{}
	// notifyFrom is, by account, how old mail may be and still be told of:
	// what an engine finds of before it started is not news, as a new
	// account's first sync or a cache synced again.
	notifyFrom map[string]time.Time
	// revealing is the thread of a notification clicked before the
	// mailboxes were read, as one that started Fumi.
	revealing *[2]int64
	// notified are the messages the notifications of this run are of, by
	// the notification's ID.
	notified    map[string]store.Arrival
	loginItem   *mygo.MenuItem // the tray's Open at login
	openAtLogin *ui.Signal[bool]
	mailDefault *ui.Signal[bool] // Fumi opens mailto links
	// The tray's icons, plain and dotted, and the one it shows, and the
	// count on the taskbar button; tests set the functions to see them
	// change.
	trayIcons     [2][]byte
	trayDot       bool
	setTrayIcon   func([]byte)
	setTrayTip    func(string)
	trayTip       string
	badge         int
	setBadgeCount func(int)
	// showNotification shows a desktop notification; tests keep them.
	showNotification func(mygo.NotificationOptions)
	// askSavePath asks where to save a file; tests answer themselves.
	askSavePath func(mygo.SaveDialogOptions) (string, error)
	// openReceived opens a file that came in a message with the app the
	// system has for it; tests keep the path.
	openReceived func(string) error
	// startFileDrag drags files made as they are dropped out of the window;
	// tests take them themselves.
	startFileDrag func(context.Context, *mygo.Window, []transfer.FilePromise, mygo.FileDragOptions) error
	About         About

	pending atomic.Bool
	// post runs a function on the main thread; tests run them themselves.
	post func(func())
}

// Sidebar items that are not a mailbox.
const (
	navSettings = "settings"
	// navAll and a role are the mailboxes of the role of every account.
	navAll     = "all:"
	navUnified = navAll + store.RoleInbox
)

// running is an account's engine, as it goes.
type running struct {
	engine backend.Engine
	cancel context.CancelFunc
	status *ui.Signal[backend.Status]
}

// New opens the cache and reads the accounts. A profile folder (-profile,
// or the data folder of a portable copy) keeps the passwords too.
func New(profile bool) (*App, error) {
	data, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return nil, err
	}
	cache, err := mygo.App.Path(mygo.PathCache)
	if err != nil {
		return nil, err
	}
	accounts, err := config.Load(data)
	if err != nil {
		return nil, err
	}
	settings, err := config.LoadSettings(data)
	if err != nil {
		log.Printf("settings: %v", err)
	}
	defaultCache := cache
	var moveErr error
	var moveTo string
	if !profile {
		cache, moveTo, moveErr = placeCache(settings, defaultCache)
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return nil, err
	}
	st, err := store.Open(filepath.Join(cache, "mail.db"))
	if err != nil {
		return nil, &cacheError{cache, err}
	}
	if st.Raised {
		// Undoing this version would bring back one that refuses the cache.
		mygo.Updater.ConfirmStart()
	}
	outbox, err := mailout.OpenOutbox(filepath.Join(data, "outbox"))
	if err != nil {
		return nil, err
	}
	desk.ShowTheme(settings.Theme)
	a := newApp(st, outbox, accounts, settings, cache)
	a.defaultCache = defaultCache
	a.dataDir = data
	if moveErr != nil {
		a.fail(func() string { return locales.CacheMoveFailed(moveTo, errorText(moveErr)) })
	}
	a.draftsDir = filepath.Join(data, "drafts")
	if a.templates, err = config.LoadTemplates(data); err != nil {
		log.Printf("templates: %v", err)
	}
	if profile {
		if a.secrets, err = config.OpenSecretFile(data, SystemSecrets{mygo.Secrets}); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// SystemSecrets is the system's credential store as config.Secrets.
type SystemSecrets struct{ mygo.SecretsModule }

func (s SystemSecrets) Set(key string, secret []byte) error { return s.SecretsModule.Set(key, secret) }

func newApp(st *store.Store, outbox *mailout.Outbox, accounts *config.Accounts, settings *config.Settings, cache string) *App {
	a := &App{
		store: st, outbox: outbox, sendKick: make(chan struct{}, 1), notifyKick: make(chan struct{}, 1), trimKick: make(chan trimPolicy, 1), usage: ui.NewSignal(cacheUse{}), notifyFrom: map[string]time.Time{}, notified: map[string]store.Arrival{}, accounts: accounts, settings: settings, cacheDir: cache, secrets: SystemSecrets{mygo.Secrets},
		http:   &http.Client{Transport: netproxy.Transport(), Timeout: time.Minute},
		unsent: map[string]*composer{}, undoing: ui.NewSet[string](), engines: map[string]*running{}, calendars: map[string]*calRunning{}, feeds: map[string]*calRunning{},
		boxes: ui.NewSignalFunc(map[string][]store.Mailbox{}, nil), nav: ui.NewSignal(""), open: map[string]*ui.Signal[bool]{}, filters: map[string]store.ListFilter{},
		unanswered: ui.NewSignalFunc([]unanswered(nil), func(x, y []unanswered) bool { return slices.Equal(x, y) }),
		savedOpen:  ui.NewSignal(true), savedUnread: ui.NewSignalFunc(map[string]int{}, maps.Equal[map[string]int]),
		renaming:      searchRenaming{query: ui.NewSignal(""), name: ui.NewSignal("")},
		shownSettings: ui.NewSignal(settings), shownAccounts: ui.NewSignal(accounts),
		typed: ui.NewSignal(""), signing: ui.NewSignal(""), openAtLogin: ui.NewSignal(false), mailDefault: ui.NewSignal(false),
		outgoing: ui.NewSignalFunc([]mailout.Item(nil), nil), composers: ui.NewSignalFunc([]*composer(nil), slices.Equal), inline: ui.NewSignal[*composer](nil),
		found:            ui.NewSignalFunc(serverSearch{}, nil),
		suggested:        ui.NewSignalFunc(peopleFound{}, nil),
		showNotification: func(o mygo.NotificationOptions) { mygo.NewNotification(o).Show() },
		askSavePath:      mygo.Dialog.Save,
		openReceived:     openReceived,
		startFileDrag:    mygo.StartFileDrag,
	}
	a.post = a.onMain
	a.reader.init()
	a.list.init()
	if last, err := st.LastMessage(); err == nil {
		a.rulesUpTo.Store(last)
	}
	return a
}

// onMain runs fn on the main thread as the window runs its handlers, the
// writes of the signals it makes told together.
func (a *App) onMain(fn func()) {
	mygo.RunOnMain(func() {
		if a.win != nil {
			a.win.Update(fn)
		} else {
			fn()
		}
	})
}

// Close stops the engines and closes the cache, as the app quits.
func (a *App) Close() {
	a.keepDrafts()
	for _, r := range a.engines {
		r.cancel()
	}
	for _, r := range a.calendars {
		r.cancel()
	}
	for _, r := range a.feeds {
		r.cancel()
	}
	a.store.Close()
}

// OpenWindow makes the main window, for desk.Main.
func (a *App) OpenWindow() *mygo.Window {
	a.win = mygo.NewWindow(kitWindow(mygo.WindowOptions{
		Title: "Fumi", Width: 1280, Height: 820, MinWidth: 924, MinHeight: 520, StateKey: "main",
		Content: ui.View(a.view),
	}))
	// Back from the system's settings, where Fumi may have become the
	// default email app.
	a.win.OnFocus(a.checkDefaultMail)
	a.win.OnClosed(func() {
		a.web = webPool{}
		a.win, a.c = nil, nil
	})
	return a.win
}

// Start starts the engines of the accounts and follows the cache.
func (a *App) Start() {
	watchRegion()
	a.language = mygo.App.ChosenLocale()
	a.store.OnChange(func(store.Change) {
		a.changed()
		a.kickNotifier()
	})
	a.openAtLogin.Set(mygo.App.OpenAtLogin())
	a.checkDefaultMail()
	last, err := a.store.LastMessage()
	if err != nil {
		log.Printf("notify: %v", err)
	}
	go a.runNotifier(last)
	mygo.Network.OnChanged(func(s mygo.NetworkStatus) {
		if s.Online {
			a.post(func() {
				for _, r := range a.engines {
					r.engine.Wake()
				}
				for _, r := range a.calendars {
					r.engine.Wake()
				}
				for _, r := range a.feeds {
					r.engine.Wake()
				}
			})
		}
	})
	for _, acc := range a.accounts.List {
		a.startEngine(acc)
		if acc.Kind == config.KindIMAP && acc.SMTP.Host == "" {
			a.findSMTP(acc)
		}
	}
	for _, sub := range a.settings.Subscriptions {
		a.startSubscription(sub, nil)
	}
	a.reload()
	a.scheduleWake()
	a.loadOutbox()
	go a.runSender(context.Background())
	go a.runTrimmer(trimPolicy{a.settings.KeepDays, a.settings.CacheLimit})
	a.pushDrafts()
}

// findSMTP looks for the server an account added before Fumi sent mail
// sends through, and keeps it.
func (a *App) findSMTP(acc config.Account) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		s, err := discover.SMTP(ctx, acc.Email, acc.IMAP, a.http)
		if err != nil {
			log.Printf("smtp %s: %v", acc.Label(), err)
			return
		}
		a.post(func() {
			for i := range a.accounts.List {
				if a.accounts.List[i].ID == acc.ID && a.accounts.List[i].SMTP.Host == "" {
					a.accounts.List[i].SMTP = s
					if err := a.saveAccounts(); err != nil {
						log.Printf("accounts: %v", err)
					}
					a.kickSender()
				}
			}
		})
	}()
}

func (a *App) startEngine(acc config.Account) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{cancel: cancel, status: ui.NewSignal(backend.Status{})}
	r.engine = a.newEngine(acc, r)
	a.engines[acc.ID] = r
	// What shows the engines' states reads them with the accounts.
	a.shownAccounts.Notify()
	// A sender's clock may run a little behind.
	a.notifyFrom[acc.ID] = time.Now().Add(-10 * time.Minute)
	go r.engine.Run(ctx)
	a.startCalendar(acc)
}

// saveAccounts saves the accounts, and shows them as they are now.
func (a *App) saveAccounts() error {
	a.shownAccounts.Notify()
	return a.accounts.Save()
}

// changed reloads what the window shows after the cache changes, at most
// every 200 ms while it changes, as a sync writes in batches.
func (a *App) changed() {
	if !a.pending.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(200*time.Millisecond, func() {
		a.pending.Store(false)
		a.post(a.reload)
	})
}

// reload reads the mailboxes, the threads of the list and the open thread
// again, off the main thread.
func (a *App) reload() {
	ids := make([]string, 0, len(a.accounts.List))
	for _, acc := range a.accounts.List {
		ids = append(ids, acc.ID)
	}
	list := a.list.src.Peek()
	var also []int64
	if found := a.found.Peek(); list.server && found.source == list {
		also = found.ids
	}
	categories := a.categories()
	one := a.settings.OneInbox
	thread, mailbox := a.reader.thread.Peek(), a.reader.mailbox
	open := a.list.opened.Peek()
	blocked := slices.Clone(a.settings.Blocked)
	snoozed := slices.Clone(a.settings.Snoozed)
	reminders, mine := slices.Clone(a.settings.Reminders), a.ownAddresses()
	muted := a.mutes()
	rules := slices.Clone(a.settings.Rules)
	searches := slices.Clone(a.settings.Searches)
	engines := map[string]backend.Engine{}
	for id, r := range a.engines {
		engines[id] = r.engine
	}
	go func() {
		boxes := map[string][]store.Mailbox{}
		for _, id := range ids {
			b, err := a.store.Mailboxes(id)
			if err != nil {
				log.Printf("mailboxes: %v", err)
			}
			for i := range b {
				if b[i].Role == store.RoleInbox {
					b[i].Unread = inboxUnread(a.store, id, b[i].ID, categories, one)
				}
			}
			boxes[id] = b
		}
		a.moveBlocked(blocked, boxes, engines)
		a.moveMuted(muted, boxes, engines)
		a.applyRules(rules, boxes, engines)
		a.wakeSnoozed(snoozed, boxes, engines)
		var scope []store.Mailbox
		if list.unified && list.role != "" {
			for _, id := range ids {
				if b, ok := unifiedBox(boxes[id], list.role); ok {
					scope = append(scope, b)
				}
			}
		}
		threads, err := list.load(a.store, categories, scope, also, one, open)
		if err != nil {
			log.Printf("threads: %v", err)
		}
		if list.query == "" {
			var snoozes []store.Mailbox
			if list.role == roleSnoozed {
				snoozes = scope
			} else if b, ok := snoozeBoxOf(boxes[list.account]); ok && list.mailbox == b.ID {
				snoozes = []store.Mailbox{b}
			}
			for _, b := range snoozes {
				if threads.until == nil {
					threads.until = map[int64]time.Time{}
				}
				maps.Copy(threads.until, a.snoozedUntil(b, snoozed))
			}
		}
		due, answered := a.checkReminders(reminders, mine)
		savedUnread := a.savedUnreadOf(searches)
		var msgs []store.Message
		var bodies map[int64]store.Body
		if thread != 0 {
			msgs, bodies = a.loadThread(thread, mailbox)
		}
		a.post(func() {
			a.boxes.Set(boxes)
			a.savedUnread.Set(savedUnread)
			a.showUnread()
			a.showReminders(due, answered)
			if l := &a.list; l.src.Peek() == list {
				a.setThreads(threads)
				if k := l.keep; k != 0 {
					l.keep = 0
					if slices.Contains(l.threads.Peek(), k) {
						l.choose(k)
						l.opened.Set(k)
					} else if a.reader.thread.Peek() == k {
						a.reader.close()
					}
				}
			}
			if a.reader.thread.Peek() == thread && thread != 0 {
				a.reader.set(msgs, bodies)
			}
			for _, tw := range a.apart {
				a.loadApart(tw)
			}
			a.ensureNav()
			if p := a.revealing; p != nil {
				if _, ok := a.mailbox("m" + strconv.FormatInt(p[0], 10)); ok {
					a.revealing = nil
					a.reveal(p[0], p[1])
				}
			}
		})
	}()
}

// ensureNav chooses the list last chosen, or else the first inbox, when
// the sidebar's choice is gone or was never made.
func (a *App) ensureNav() {
	nav := a.nav.Peek()
	if nav == navSettings || nav == navCalendar || (nav == navOutbox && len(a.outgoing.Peek()) > 0) || a.listed(nav) {
		return
	}
	if last := a.settings.Last; a.listed(last) {
		a.choose(last)
	} else if home := a.homeNav(); home != "" {
		a.choose(home)
	}
}

// listed says whether the sidebar lists a list of threads as nav.
func (a *App) listed(nav string) bool {
	if role, ok := strings.CutPrefix(nav, navAll); ok {
		return len(a.accounts.List) > 1 && slices.Contains(a.unifiedShown(), role)
	}
	_, box := a.mailbox(nav)
	_, saved := a.savedSearch(nav)
	return box || saved
}

// remember keeps nav as the list to show at the next start.
func (a *App) remember(nav string) {
	if a.settings.Last == nav {
		return
	}
	a.settings.Last = nav
	if err := a.settings.Save(); err != nil {
		log.Printf("settings: %v", err)
	}
}

// openSettings shows Settings, which leads back to what showed before.
func (a *App) openSettings() {
	if nav := a.nav.Peek(); nav != navSettings {
		a.back = nav
		a.nav.Set(navSettings)
	}
}

// navName is the title of what a sidebar ID shows.
func (a *App) navName(nav string) string {
	if role, ok := strings.CutPrefix(nav, navAll); ok {
		return roleName(role)
	}
	switch nav {
	case navCalendar:
		return locales.ViewCalendar()
	case navOutbox:
		return locales.ViewOutbox()
	}
	if b, ok := a.mailbox(nav); ok {
		return mailboxName(b)
	}
	return "Fumi"
}

// mailbox returns the mailbox of a sidebar ID.
func (a *App) mailbox(nav string) (store.Mailbox, bool) {
	id, err := strconv.ParseInt(strings.TrimPrefix(nav, "m"), 10, 64)
	if err != nil || !strings.HasPrefix(nav, "m") {
		return store.Mailbox{}, false
	}
	for _, boxes := range a.boxes.Get() {
		if i := slices.IndexFunc(boxes, func(b store.Mailbox) bool { return b.ID == id }); i >= 0 {
			return boxes[i], true
		}
	}
	return store.Mailbox{}, false
}

// choose shows what the sidebar's item nav names.
func (a *App) choose(nav string) {
	a.nav.Set(nav)
	var src listSource
	if sv, ok := a.savedSearch(nav); ok {
		a.remember(nav)
		src = listSource{query: sv.Query, unified: true}
		a.typed.Set(sv.Query)
		if a.list.src.Peek() != src {
			a.list.show(src)
			a.reader.close()
			a.reload()
		}
		return
	} else if role, ok := strings.CutPrefix(nav, navAll); ok {
		src = listSource{unified: true, role: role, inbox: role == store.RoleInbox}
	} else if b, ok := a.mailbox(nav); ok {
		src = listSource{account: b.Account, mailbox: b.ID, inbox: b.Role == store.RoleInbox}
	} else {
		return
	}
	a.remember(nav)
	src.filter = a.filters[nav]
	if cur := a.list.src.Peek(); cur.unified != src.unified || cur.role != src.role || cur.mailbox != src.mailbox || cur.query != "" {
		a.list.show(src)
		a.reader.close()
		a.reload()
	}
}

// engine returns the engine of an account.
func (a *App) engine(account string) backend.Engine {
	if r, ok := a.engines[account]; ok {
		return r.engine
	}
	return nil
}

// errorText says an engine's or a request's error in the user's words.
func errorText(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, oauth.ErrRevoked):
		return locales.AppSignInExpired()
	case errors.Is(err, gmail.ErrNoExpunge):
		return locales.AppGmailNoExpunge()
	case errors.Is(err, backend.ErrAuth):
		return locales.AppAuthRejected()
	case errors.Is(err, backend.ErrNoSMTP):
		return locales.AppNoSMTP()
	case errors.Is(err, backend.ErrMailboxGone):
		return locales.AppMailboxGone()
	case errors.Is(err, context.DeadlineExceeded):
		return locales.AppNoResponse()
	}
	return err.Error()
}
