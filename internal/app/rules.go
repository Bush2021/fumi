package app

import (
	"errors"
	"log"
	"slices"
	"strconv"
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

// ruleOps makes the ops of rules on the matches each found, by account,
// with due as their time: a flag each asks for, and the first move.
// boxes are the mailboxes of each account.
func ruleOps(rules []config.Rule, found [][]store.Match, boxes map[string][]store.Mailbox, due time.Time) map[string][]store.Op {
	out := map[string][]store.Op{}
	moved := map[int64]bool{}
	flagged := map[int64]store.Flags{}
	for i, r := range rules {
		for _, m := range found[i] {
			flag := func(f store.Flags) {
				if m.Flags&f == 0 && flagged[m.ID]&f == 0 {
					flagged[m.ID] |= f
					out[m.Account] = append(out[m.Account], store.Op{Message: m.ID, Kind: store.OpFlag, Flag: f, Set: true, Due: due})
				}
			}
			if r.Read {
				flag(store.Seen)
			}
			if r.Star {
				flag(store.Flagged)
			}
			if moved[m.ID] {
				continue
			}
			if dest, ok := ruleDest(r, boxes[m.Account]); ok {
				moved[m.ID] = true
				out[m.Account] = append(out[m.Account], store.Op{Message: m.ID, Kind: store.OpMove, Dest: dest.ID, Due: due})
			}
		}
	}
	return out
}

// ruleDest is the mailbox a rule moves to, of an account's mailboxes.
func ruleDest(r config.Rule, boxes []store.Mailbox) (store.Mailbox, bool) {
	switch {
	case r.Archive:
		return archiveBoxOf(boxes)
	case r.Folder != "":
		if i := slices.IndexFunc(boxes, func(b store.Mailbox) bool { return b.Name == r.Folder && !b.NoSelect }); i >= 0 {
			return boxes[i], true
		}
	}
	return store.Mailbox{}, false
}

// ruleMatches returns what each rule finds of the mail the cache added
// after the message after. It runs off the main thread.
func (a *App) ruleMatches(rules []config.Rule, after int64) [][]store.Match {
	out := make([][]store.Match, len(rules))
	for i, r := range rules {
		got, err := a.store.InboxMatches(r.Account, after, r.Since, store.Parse(r.Query))
		if err != nil {
			log.Printf("rules: %v", err)
		}
		out[i] = got
	}
	return out
}

// quietByRules returns the messages of found that rules keep quiet: those
// they move away from the inbox, or asked not to tell of.
func quietByRules(rules []config.Rule, found [][]store.Match) map[int64]bool {
	out := map[int64]bool{}
	for i, r := range rules {
		if r.Quiet || r.Archive || r.Folder != "" {
			for _, m := range found[i] {
				out[m.ID] = true
			}
		}
	}
	return out
}

// applyRules does the rules to the mail that came to the inboxes since it
// last looked. It runs off the main thread.
func (a *App) applyRules(rules []config.Rule, boxes map[string][]store.Mailbox, engines map[string]backend.Engine) {
	if len(rules) == 0 {
		return
	}
	a.passMu.Lock()
	defer a.passMu.Unlock()
	last, err := a.store.LastMessage()
	if err != nil {
		log.Printf("rules: %v", err)
		return
	}
	found := a.ruleMatches(rules, a.rulesUpTo.Load())
	a.rulesUpTo.Store(last)
	for account, ops := range ruleOps(rules, found, boxes, time.Now()) {
		if _, err := a.store.Enqueue(account, ops); err != nil {
			log.Printf("rules: %v", err)
			continue
		}
		if e := engines[account]; e != nil {
			e.Kick()
		}
	}
}

// ruleForm is the dialog that makes or changes a rule.
type ruleForm struct {
	open     *ui.Signal[bool]
	id       string // the rule changed, "" for a new one
	query    *ui.Signal[string]
	account  *ui.Signal[string] // the label chosen
	move     *ui.Signal[string] // the label chosen
	read     *ui.Signal[bool]
	star     *ui.Signal[bool]
	quiet    *ui.Signal[bool]
	now      *ui.Signal[bool] // apply to the inbox's mail too
	count    *ui.Signal[int]  // what the search finds in the inbox now, -1 while counting
	since    time.Time
	counting func()
}

func (f *ruleForm) init() {
	if f.open == nil {
		f.open, f.query, f.account, f.move = ui.NewSignal(false), ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
		f.read, f.star, f.quiet, f.now, f.count = ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(-1)
	}
}

// ruleAccounts are the labels of the accounts a rule may be of, and their
// IDs: every account first.
func (a *App) ruleAccounts() (labels, ids []string) {
	labels, ids = []string{locales.RulesAllAccounts()}, []string{""}
	for _, acc := range a.shownAccounts.Get().List {
		labels, ids = append(labels, acc.Label()), append(ids, acc.ID)
	}
	return labels, ids
}

// ruleMoves are the labels of where a rule of an account may move mail,
// and the mailboxes' names: nowhere, the archive, and the account's
// folders.
func (a *App) ruleMoves(account string) (labels, names []string) {
	labels, names = []string{locales.RulesNoMove(), locales.Archive()}, []string{"", ""}
	if account == "" {
		return labels, names
	}
	for _, b := range sorted(a.boxes.Get()[account]) {
		if b.NoSelect || b.Role == store.RoleInbox || b.Role == store.RoleArchive || b.Role == store.RoleAll || b.Role == store.RoleSent || b.Role == store.RoleDrafts {
			continue
		}
		labels, names = append(labels, boxPath(b)), append(names, b.Name)
	}
	return labels, names
}

// newRule opens the dialog for a rule of query.
func (a *App) newRule(query string) {
	f := &a.ruleQ
	f.init()
	f.id, f.since = "", time.Time{}
	f.query.Set(query)
	f.account.Set(locales.RulesAllAccounts())
	if acc, ok := a.account(a.list.src.Peek().account); ok && len(a.accounts.List) > 1 && !a.list.src.Peek().unified {
		f.account.Set(acc.Label())
	}
	f.move.Set(locales.Archive())
	f.read.Set(false)
	f.star.Set(false)
	f.quiet.Set(false)
	f.now.Set(false)
	f.open.Set(true)
	a.countRule()
}

func (a *App) editRule(r config.Rule) {
	a.newRule(r.Query)
	f := &a.ruleQ
	f.id, f.since = r.ID, r.Since
	labels, ids := a.ruleAccounts()
	f.account.Set(labels[max(slices.Index(ids, r.Account), 0)])
	moves, names := a.ruleMoves(r.Account)
	switch {
	case r.Archive:
		f.move.Set(locales.Archive())
	case r.Folder != "":
		f.move.Set(moves[max(slices.Index(names, r.Folder), 0)])
	default:
		f.move.Set(locales.RulesNoMove())
	}
	f.read.Set(r.Read)
	f.star.Set(r.Star)
	f.quiet.Set(r.Quiet)
}

// ruleOf is the rule the dialog holds.
func (a *App) ruleOf() config.Rule {
	f := &a.ruleQ
	labels, ids := a.ruleAccounts()
	r := config.Rule{ID: f.id, Query: strings.TrimSpace(f.query.Peek()), Account: ids[max(slices.Index(labels, f.account.Peek()), 0)],
		Read: f.read.Peek(), Star: f.star.Peek(), Quiet: f.quiet.Peek(), Since: f.since}
	moves, names := a.ruleMoves(r.Account)
	switch i := slices.Index(moves, f.move.Peek()); {
	case i == 1:
		r.Archive = true
	case i > 1:
		r.Folder = names[i]
	}
	return r
}

func ruleDoes(r config.Rule) bool { return r.Archive || r.Folder != "" || r.Read || r.Star || r.Quiet }

// countRule counts, once typing pauses, what the search finds in the
// inbox.
func (a *App) countRule() {
	f := &a.ruleQ
	if f.counting != nil {
		f.counting()
		f.counting = nil
	}
	if a.c == nil {
		return
	}
	f.count.Set(-1)
	c := a.c
	f.counting = c.After(searchDelay, func() {
		f.counting = nil
		r := a.ruleOf()
		go func() {
			got, err := a.store.InboxMatches(r.Account, 0, time.Time{}, store.Parse(r.Query))
			if err != nil {
				log.Printf("rules: %v", err)
			}
			a.post(func() {
				if a.ruleOf() == r {
					f.count.Set(len(got))
				}
			})
		}()
	})
}

func (a *App) ruleDialog() {
	f := &a.ruleQ
	f.init()
	ui.Dialog(f.open, func(ui.Element) {
		ui.Column().Style(s.Width(440), s.Gap(16)).Children(func() {
			ui.Text(func() string {
				if f.id != "" {
					return locales.RulesEditTitle()
				}
				return locales.RulesNewTitle()
			}).Style(dialogTitle)
			ui.Field(locales.RulesWhen(), func() {
				ui.TextInput(f.query).OnChange(a.countRule).Placeholder("from:github subject:invoice").Key("rule-query").AutoFocus().Label(locales.RulesWhen())
			})
			kit.Muted(func() string {
				switch n := f.count.Get(); {
				case strings.TrimSpace(f.query.Get()) == "":
					return locales.RulesQueryNote()
				case n < 0:
					return locales.RulesCounting()
				default:
					return locales.RulesMatches(n)
				}
			})
			ui.Show(func() bool { return len(a.shownAccounts.Get().List) > 1 }, func() {
				ui.Field(locales.RulesAccount(), func() {
					labels, _ := a.ruleAccounts()
					kit.Select(f.account, labels, func() {
						f.move.Set(locales.Archive())
						a.countRule()
					}).Key("rule-account").Label(locales.RulesAccount())
				})
			})
			ui.Field(locales.RulesMove(), func() {
				ui.Dynamic(func() {
					_, ids := a.ruleAccounts()
					labels, _ := a.ruleAccounts()
					account := ids[max(slices.Index(labels, f.account.Get()), 0)]
					moves, _ := a.ruleMoves(account)
					kit.Select(f.move, moves, func() {}).Key("rule-move").Label(locales.RulesMove())
				})
			})
			ui.Column().Style(s.Gap(8)).Children(func() {
				kit.Checkbox(f.read, locales.MarkRead()).Key("rule-read")
				kit.Checkbox(f.star, locales.Star()).Key("rule-star")
				kit.Checkbox(f.quiet, locales.RulesQuiet()).Key("rule-quiet")
			})
			kit.Checkbox(f.now, locales.RulesApplyNow()).Key("rule-now")
			ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
				kit.Button(locales.Cancel()).OnClick(func() { f.open.Set(false) })
				ui.PrimaryButton(locales.Save()).Key("rule-save").Disabled(func() bool {
					f.query.Get()
					f.move.Get()
					f.read.Get()
					f.star.Get()
					f.quiet.Get()
					r := ui.Untrack(a.ruleOf)
					return r.Query == "" || !ruleDoes(r)
				}).OnClick(a.saveRule)
			})
		})
	})
}

func (a *App) saveRule() {
	f := &a.ruleQ
	r := a.ruleOf()
	if r.Query == "" || !ruleDoes(r) {
		return
	}
	if r.ID == "" {
		r.ID, r.Since = strconv.FormatInt(time.Now().UnixNano(), 10), time.Now()
	}
	rules := slices.Clone(a.settings.Rules)
	if i := slices.IndexFunc(rules, func(x config.Rule) bool { return x.ID == r.ID }); i >= 0 {
		rules[i] = r
	} else {
		rules = append(rules, r)
	}
	a.settings.Rules = rules
	a.saveSettings()
	f.open.Set(false)
	if f.now.Peek() {
		a.applyRuleNow(r)
	}
}

func (a *App) dropRule(id string) {
	a.settings.Rules = slices.DeleteFunc(slices.Clone(a.settings.Rules), func(r config.Rule) bool { return r.ID == id })
	a.saveSettings()
}

// applyRuleNow does a rule to the mail of the inbox it finds, which the
// toast may take back.
func (a *App) applyRuleNow(r config.Rule) {
	boxes := a.boxes.Peek()
	engines := map[string]backend.Engine{}
	for id, e := range a.engines {
		engines[id] = e.engine
	}
	go func() {
		got, err := a.store.InboxMatches(r.Account, 0, time.Time{}, store.Parse(r.Query))
		var parts []undoPart
		var errs []error
		n := len(got)
		for account, ops := range ruleOps([]config.Rule{r}, [][]store.Match{got}, boxes, time.Now().Add(undoWindow)) {
			ids, err := a.store.Enqueue(account, ops)
			errs = append(errs, err)
			if len(ids) > 0 {
				parts = append(parts, undoPart{account, ids})
			}
			if e := engines[account]; e != nil {
				e.Kick()
			}
		}
		err = errors.Join(append(errs, err)...)
		a.post(func() {
			if err != nil {
				log.Printf("rules: %v", err)
				a.fail(func() string { return locales.ActionsFailed(errorText(err)) })
				return
			}
			if len(parts) == 0 {
				return
			}
			a.reload()
			undoID++
			a.undo = undoable{id: undoID, parts: parts}
			u := a.undo
			a.toast(func() ui.Toast {
				return ui.Toast{ID: "moved", Title: locales.RulesApplied(n), Timeout: undoWindow, Action: locales.Undo(),
					OnAction: func() { a.takeBack(u) },
					OnClose: func() {
						if a.undo.id == u.id {
							a.undo = undoable{}
						}
					}}
			})
		})
	}()
}

// ruleText says what a rule does, and of which account, as the
// mailboxes and accounts are when its row is made.
func (a *App) ruleText(r config.Rule) string {
	var does []string
	switch {
	case r.Archive:
		does = append(does, locales.Archive())
	case r.Folder != "":
		if i := slices.IndexFunc(a.boxes.Peek()[r.Account], func(b store.Mailbox) bool { return b.Name == r.Folder }); i >= 0 {
			does = append(does, locales.RulesMoveTo(boxPath(a.boxes.Peek()[r.Account][i])))
		} else {
			does = append(does, locales.RulesMoveTo(r.Folder))
		}
	}
	if r.Read {
		does = append(does, locales.MarkRead())
	}
	if r.Star {
		does = append(does, locales.Star())
	}
	if r.Quiet {
		does = append(does, locales.RulesQuiet())
	}
	if r.Account != "" && len(a.shownAccounts.Peek().List) > 1 {
		if acc, ok := a.account(r.Account); ok {
			does = append(does, acc.Label())
		}
	}
	return strings.Join(does, locales.RulesSeparator())
}

// rulesSettings lists the rules, and adds one.
func (a *App) rulesSettings() {
	rules := func() []config.Rule { return a.shownSettings.Get().Rules }
	kit.Heading(locales.RulesTitle())
	kit.Panel(func() {
		ui.For(rules, func(r config.Rule) string { return r.ID }, func(r config.Rule) {
			kit.SettingRow(r.Query, a.ruleText(r), func() {
				kit.Button(locales.RulesEdit()).Key("edit").OnClick(func() { a.editRule(r) })
				kit.Button(locales.Delete()).Key("delete").OnClick(func() { a.dropRule(r.ID) })
			}).Key(r.ID)
		})
		kit.SettingRow(locales.RulesAdd(), "", func() {
			kit.Button(locales.RulesAddButton()).Key("add-rule").OnClick(func() { a.newRule("") })
		}).Key("add-rule")
	})
}
