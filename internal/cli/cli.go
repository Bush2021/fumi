// Package cli runs the commands of fumi, which read what Fumi keeps of the
// user's mail and calendars for scripts and assistants: the accounts and
// their folders, searches, threads and events. They read the profile's
// files and never write them, nor reach a server.
package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Bush2021/fumi/internal/caldav"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/internal/webcal"
)

// The exit codes of a command: 1 for what went wrong while it ran, 2 for
// what the command line got wrong.
const (
	exitFailed = 1
	exitUsage  = 2
)

// command is a command of fumi. flags adds its own flags to fs and
// returns what runs it with the arguments left.
type command struct {
	name, args, about string
	flags             func(fs *flag.FlagSet) func(e *env, args []string) error
}

var commands = []command{
	{"accounts", "", "Lists the accounts, with their folders and calendars.", accountsFlags},
	{"search", "[query]", searchAbout, searchFlags},
	{"show", "<thread>", "Prints the messages of a thread, the earliest first, with the text of their\n" +
		"bodies. A body Fumi has not downloaded is not fetched: its snippet stands in.", showFlags},
	{"events", "", "Lists the events of the next 7 days, or of the days -since and -until give,\n" +
		"in the calendars Fumi shows: each occurrence of a recurring event, in the\n" +
		"local time.", eventsFlags},
}

const usage = `usage: fumi [-profile <dir>] <command> [flags] [arguments]

Reads the mail and calendars Fumi keeps on this computer, as of its last
sync, whether or not Fumi is running. Commands change nothing and never
contact a server.

  accounts          accounts with their folders and calendars
  search [query]    threads matching a query, or the latest in the inboxes
  show <thread>     the messages of one thread
  events            events in the next 7 days, or in the days you give

Every command takes -json (JSON for scripts) and -profile <dir> (the data
folder of a portable Fumi, or one started with -profile).
Run "fumi <command> -h" for a command's flags.
`

// Usage writes how to use the commands.
func Usage(w io.Writer) { io.WriteString(w, usage) }

// env is what a command runs with.
type env struct {
	out, err io.Writer
	json     bool
	profile
}

// Run runs the command that args start with, on the profile in the folder
// profile, or the user's for "", and returns its exit code.
func Run(args []string, profile string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" {
		Usage(stdout)
		return 0
	}
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == args[0] })
	if i < 0 {
		fmt.Fprintf(stderr, "fumi: no command %q\n\n%s", args[0], usage)
		return exitUsage
	}
	cmd := commands[i]
	fs := flag.NewFlagSet("fumi "+cmd.name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	e := &env{out: stdout, err: stderr}
	fs.BoolVar(&e.json, "json", false, "write JSON, for scripts")
	fs.StringVar(&profile, "profile", profile, "read the profile in `dir`: what Fumi was started with -profile, or a portable Fumi's data folder")
	run := cmd.flags(fs)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "usage: fumi %s\n\n%s\n\n", strings.TrimSpace(cmd.name+" [flags] "+cmd.args), cmd.about)
		fs.PrintDefaults()
	}
	rest, err := parse(fs, args[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return exitUsage
	}
	if e.data, e.cache, err = Dirs(profile); err == nil {
		err = run(e, rest)
	}
	if err != nil {
		fmt.Fprintf(stderr, "fumi: %v\n", err)
		if errors.As(err, new(usageError)) {
			return exitUsage
		}
		return exitFailed
	}
	return 0
}

// parse parses the flags of args wherever they are, as assistants often
// write them after the arguments, and returns the arguments. Those after
// "--" are arguments.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		left := fs.Args()
		if len(left) == 0 {
			return rest, nil
		}
		if n := len(args) - len(left); n > 0 && args[n-1] == "--" {
			return append(rest, left...), nil
		}
		rest, args = append(rest, left[0]), left[1:]
	}
}

// usageError is a mistake of the command line.
type usageError struct{ error }

func usagef(format string, a ...any) error { return usageError{fmt.Errorf(format, a...)} }

// writeJSON writes v as one line of JSON, with addresses' angle brackets
// as they are.
func (e *env) writeJSON(v any) error {
	enc := json.NewEncoder(e.out)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// note tells something the output leaves out, apart from the output.
func (e *env) note(format string, a ...any) {
	fmt.Fprintf(e.err, "fumi: "+format+"\n", a...)
}

// Dirs returns where Fumi keeps the files of a profile folder, or with
// none, the user's: those MyGo names for an app named Fumi, and the cache
// where the user moved it, or where it stays until Fumi next starts to
// move it. Unlike MyGo's, it makes none of them.
func Dirs(profile string) (data, cache string, err error) {
	if profile != "" {
		return profile, filepath.Join(profile, "cache"), nil
	}
	if data, err = os.UserConfigDir(); err != nil {
		return "", "", err
	}
	if cache, err = os.UserCacheDir(); err != nil {
		return "", "", err
	}
	data, cache = filepath.Join(data, "Fumi"), filepath.Join(cache, "Fumi")
	if s, err := config.ReadSettings(data); err == nil {
		switch {
		case s.CacheFrom != "":
			cache = s.CacheFrom
		case s.CacheDir != "":
			cache = s.CacheDir
		}
	}
	return data, cache, nil
}

// profile is the folders of a Fumi profile.
type profile struct {
	data, cache string
}

func (p profile) accounts() ([]config.Account, error) {
	a, err := config.Load(p.data)
	if err != nil {
		return nil, fmt.Errorf("cannot read Fumi's accounts in %s: %w", p.data, err)
	}
	if len(a.List) == 0 {
		return nil, fmt.Errorf("Fumi has no accounts in %s", p.data)
	}
	return a.List, nil
}

// open opens the cache for the length of one command: Windows keeps an
// open file from being deleted, as Fumi does when it moves its cache.
func (p profile) open() (*store.Store, error) {
	path := filepath.Join(p.cache, "mail.db")
	s, err := store.OpenReadOnly(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("Fumi has no mail in %s yet: it keeps it once it runs with this profile", p.cache)
	case errors.Is(err, store.ErrNewer):
		return nil, fmt.Errorf("the mail in %s was kept by a newer version of Fumi (%w); run that version's command", p.cache, err)
	case errors.Is(err, store.ErrOlder):
		return nil, fmt.Errorf("the mail in %s was kept by an earlier version of Fumi (%w); start Fumi once to upgrade it", p.cache, err)
	case err != nil:
		return nil, fmt.Errorf("cannot read Fumi's mail in %s: %w", p.cache, err)
	}
	return s, nil
}

// calendars returns the calendars of an account as Fumi last synced them,
// none when it has not.
func (p profile) calendars(id string) ([]caldav.Calendar, error) {
	cals, err := caldav.Load(filepath.Join(p.cache, "calendars", id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return cals, err
}

// settings returns Fumi's settings, which name the calendars subscribed
// to and those the 日历 page leaves out.
func (p profile) settings() (*config.Settings, error) {
	s, err := config.ReadSettings(p.data)
	if err != nil {
		return nil, fmt.Errorf("cannot read Fumi's settings in %s: %w", p.data, err)
	}
	return s, nil
}

// subscribed is a calendar subscribed to, as Fumi last read it.
type subscribed struct {
	name   string // as the 日历 page names it
	hidden bool
	snap   *webcal.Snapshot // nil when Fumi has not read it
	err    error
}

// subscribed returns the calendars subscribed to.
func (p profile) subscribed(s *config.Settings) []subscribed {
	var out []subscribed
	for _, sub := range s.Subscriptions {
		snap, err := webcal.Load(filepath.Join(p.cache, "calendars", "subscription-"+sub.ID+".json"))
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		x := subscribed{name: sub.Name, hidden: slices.Contains(s.HiddenCalendars, sub.ID), snap: snap, err: err}
		if x.name == "" && snap != nil {
			x.name = snap.Name
		}
		if x.name == "" {
			x.name = "Calendar"
		}
		out = append(out, x)
	}
	return out
}

func hiddenKey(account, path string) string { return account + " " + path }

// pick returns the accounts a name chooses: the one with that ID or
// address, or every one for "".
func pick(list []config.Account, name string) ([]config.Account, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return list, nil
	}
	for _, a := range list {
		if a.ID == name || strings.EqualFold(a.Email, name) || strings.EqualFold(a.Username, name) ||
			slices.ContainsFunc(a.Aliases, func(id config.Identity) bool { return strings.EqualFold(id.Email, name) }) {
			return []config.Account{a}, nil
		}
	}
	var names []string
	for _, a := range list {
		names = append(names, a.Label())
	}
	return nil, usagef("no account %q; the accounts are %s", name, strings.Join(names, ", "))
}

func labelsOf(list []config.Account) map[string]string {
	m := map[string]string{}
	for _, a := range list {
		m[a.ID] = a.Label()
	}
	return m
}

// day reads a date, YYYY-MM-DD, as the midnight that starts it in the
// local time, or a time in RFC 3339. end makes a date the midnight that
// ends it.
func day(name, s string, end bool) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, time.Local); err == nil {
		if end {
			t = t.AddDate(0, 0, 1)
		}
		return t, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, usagef("-%s: %q is neither a date (YYYY-MM-DD) nor a time in RFC 3339", name, s)
	}
	return t, nil
}

// stamp writes a time for JSON, in the local time.
func stamp(t time.Time) string { return t.Local().Format(time.RFC3339) }

// clock writes a time for people, in the local time.
func clock(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }
