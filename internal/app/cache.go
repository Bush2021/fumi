package app

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
	"github.com/Bush2021/fumi/locales"
)

// recentBodies is the span of mail whose bodies the engines fetch as it
// comes: trimming leaves them, which would only come back.
const recentBodies = 30 * 24 * time.Hour

var (
	keepChoices  = []int{0, 365, 182, 91}                          // days, 0 all
	limitChoices = []int64{0, 1 << 30, 2 << 30, 5 << 30, 10 << 30} // bytes, 0 any
)

// trimPolicy is how much of the mail's bodies the cache keeps.
type trimPolicy struct {
	keepDays int
	limit    int64
}

// trimCache drops the bodies of the mail older than the policy keeps, then
// of the earliest mail while the cache takes more room than it allows,
// never those of the last 30 days, and the files opened from them. It
// returns how many messages it dropped the bodies of.
func trimCache(st *store.Store, dir string, p trimPolicy, now time.Time) (int, error) {
	if p.keepDays == 0 && p.limit == 0 {
		return 0, nil
	}
	kept, err := st.BodiesBefore(now.Add(-recentBodies))
	if err != nil {
		return 0, err
	}
	var drop []int64
	i := 0
	if p.keepDays > 0 {
		cut := now.AddDate(0, 0, -p.keepDays)
		for ; i < len(kept) && kept[i].Date.Before(cut); i++ {
			drop = append(drop, kept[i].ID)
		}
	}
	if p.limit > 0 {
		// A body dropped takes the files opened from it along.
		freed := func(b store.KeptBody) int64 {
			return b.Bytes + dirSize(filepath.Join(dir, "attachments", strconv.FormatInt(b.ID, 10)))
		}
		over := dirSize(dir) - p.limit
		for _, b := range kept[:i] {
			over -= freed(b)
		}
		for ; over > 0 && i < len(kept); i++ {
			drop = append(drop, kept[i].ID)
			over -= freed(kept[i])
		}
	}
	if len(drop) == 0 {
		return 0, nil
	}
	if err := st.DropBodies(drop); err != nil {
		return 0, err
	}
	for _, id := range drop {
		os.RemoveAll(filepath.Join(dir, "attachments", strconv.FormatInt(id, 10)))
	}
	return len(drop), st.Compact()
}

// dirSize is the bytes the files of a folder take.
func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		// Not d.Info: on Windows it reads the size the folder lists, which
		// lags behind a file kept open, as SQLite keeps its log.
		if err == nil && !d.IsDir() {
			if fi, err := os.Stat(path); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// runTrimmer trims the cache a minute after Fumi starts, every six hours
// after, and as the user changes the policy.
func (a *App) runTrimmer(p trimPolicy) {
	t := time.NewTimer(time.Minute)
	for {
		select {
		case p = <-a.trimKick:
		case <-t.C:
		}
		t.Reset(6 * time.Hour)
		n, err := trimCache(a.store, a.cacheDir, p, time.Now())
		if err != nil {
			log.Printf("cache: %v", err)
		}
		if n > 0 {
			log.Printf("cache: dropped the bodies of %d messages", n)
			a.post(a.measureCache)
		}
	}
}

func (a *App) setTrim() {
	a.saveSettings()
	// The trimmer takes the latest policy: one it has not taken yet gives
	// way.
	select {
	case <-a.trimKick:
	default:
	}
	a.trimKick <- trimPolicy{a.settings.KeepDays, a.settings.CacheLimit}
}

// cacheUse is what Settings says of the cache: the bytes it takes and its
// earliest mail.
type cacheUse struct {
	measured bool
	bytes    int64
	oldest   time.Time
}

// measureCache measures the cache, off the main thread.
func (a *App) measureCache() {
	go func() {
		use := cacheUse{measured: true, bytes: dirSize(a.cacheDir)}
		var err error
		if use.oldest, err = a.store.Oldest(); err != nil {
			log.Printf("cache: %v", err)
		}
		a.post(func() { a.usage.Set(use) })
	}()
}

// cacheFiles are what the cache keeps in its folder. A move takes these
// alone: the folder may hold other files, as the default one holds MyGo's.
var cacheFiles = []string{"mail.db", "mail.db-wal", "mail.db-shm", "attachments", "calendars"}

// moveMark is the file a move leaves in the folder the cache moves to,
// naming the folder it moves from, until the files there are deleted. A
// start after a crash tells by it which files are a move's own.
const moveMark = ".fumi-move"

// moveCache copies the cache's files from one folder into another and
// checks the copy; dropMoved deletes them where they were once the other
// folder is the cache's. It copies into no folder that has a file of a
// cache, and when it fails it deletes what it copied.
func moveCache(from, to string) error {
	if _, err := os.Stat(filepath.Join(to, moveMark)); err == nil {
		// The copy of a move a crash cut short.
		undoCopy(to, cacheFiles)
	}
	var names []string
	for _, n := range cacheFiles {
		_, err := os.Lstat(filepath.Join(from, n))
		if err == nil {
			names = append(names, n)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if len(names) == 0 {
		return nil
	}
	if err := cacheFree(to); err != nil {
		return err
	}
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(to, moveMark), []byte(from), 0o600); err != nil {
		return err
	}
	for i, n := range names {
		src, dst := filepath.Join(from, n), filepath.Join(to, n)
		fi, err := os.Lstat(src)
		if err == nil {
			if fi.IsDir() {
				err = os.CopyFS(dst, os.DirFS(src))
				if err == nil && n == "attachments" {
					markFolder(dst)
				}
			} else {
				err = copyFile(src, dst)
			}
		}
		if err != nil {
			made := names[:i]
			if !errors.Is(err, fs.ErrExist) {
				made = names[:i+1]
			}
			undoCopy(to, made)
			return err
		}
	}
	if slices.Contains(names, "mail.db") {
		st, err := store.OpenReadOnly(filepath.Join(to, "mail.db"))
		if err == nil {
			st.Close()
		} else if !errors.Is(err, store.ErrNewer) && !errors.Is(err, store.ErrOlder) {
			undoCopy(to, names)
			return fmt.Errorf("the copy in %s does not open: %w", to, err)
		}
	}
	return nil
}

// markFolder marks the files in a folder as from the internet, as a copy
// comes without the marks.
func markFolder(dir string) {
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			err = markReceived(path)
		}
		return err
	})
	if err != nil {
		log.Printf("mark the attachments as from the internet: %v", err)
	}
}

// placeCache returns the cache's folder as Fumi starts, the default one
// unless the user chose another, moving the cache there first when asked.
// The new folder is the cache's once the settings say so; when the move
// fails, the cache stays where it was, and failedTo is where it did not
// go.
func placeCache(settings *config.Settings, defaultCache string) (cache, failedTo string, err error) {
	cache = defaultCache
	if settings.CacheDir != "" {
		cache = settings.CacheDir
	}
	from := settings.CacheFrom
	if from == "" {
		// A move whose old files were not all deleted.
		dropMoved(cache)
		return cache, "", nil
	}
	settings.CacheFrom = ""
	if from != cache {
		if err = moveCache(from, cache); err == nil {
			if err = settings.Save(); err != nil {
				undoCopy(cache, cacheFiles)
			}
		}
		if err == nil {
			dropMoved(cache)
		} else {
			log.Printf("cache: %v", err)
			settings.CacheDir = from
			if from == defaultCache {
				settings.CacheDir = ""
			}
			failedTo, cache = cache, from
		}
	}
	if err := settings.Save(); err != nil {
		log.Printf("settings: %v", err)
	}
	return cache, failedTo, err
}

// RemoveMovedCache deletes the cache from a folder the user moved it to,
// for the uninstaller, which deletes only Fumi's own folders: the cache's
// files, a move's mark, and the folder once nothing else is in it.
func RemoveMovedCache(data string) error {
	s, err := config.ReadSettings(data)
	if err != nil {
		return err
	}
	for _, dir := range []string{s.CacheDir, s.CacheFrom} {
		if dir == "" {
			continue
		}
		for _, n := range append(slices.Clone(cacheFiles), moveMark) {
			if err := os.RemoveAll(filepath.Join(dir, n)); err != nil {
				return err
			}
		}
		os.Remove(dir)
	}
	return nil
}

// cacheError is why the cache in dir did not open.
type cacheError struct {
	dir string
	err error
}

func (e *cacheError) Error() string { return e.err.Error() }
func (e *cacheError) Unwrap() error { return e.err }

// TellStartFailed says why New failed. For a cache that cannot be read, it
// offers to sync the mail again, and starts Fumi again when the user
// takes it: only the user gives a cache up.
func TellStartFailed(err error) {
	ce, ok := errors.AsType[*cacheError](err)
	switch {
	case errors.Is(err, store.ErrNewer):
		mygo.Dialog.Error(locales.StartupFailed(), locales.CacheNewer())
		return
	case !ok || !errors.Is(err, store.ErrDamaged) && !errors.Is(err, store.ErrOlder):
		mygo.Dialog.Error(locales.StartupFailed(), err.Error())
		return
	}
	res, derr := mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageError, Message: locales.CacheUnreadable(), Detail: locales.CacheUnreadableDetail(),
		Buttons: []string{locales.CacheSyncAgain(), locales.CacheQuit()}, DefaultButton: 1, CancelButton: 1, DestructiveButtons: []int{0}})
	if derr != nil || res.Button != 0 {
		return
	}
	if err := forgetMail(ce.dir); err != nil {
		mygo.Dialog.Error(locales.StartupFailed(), err.Error())
		return
	}
	mygo.App.Relaunch()
}

// forgetMail deletes the mail from the cache's folder, with the files
// opened from it: they are kept by the messages' IDs, which a new cache
// gives to other messages.
func forgetMail(dir string) error {
	for _, n := range []string{"mail.db", "mail.db-wal", "mail.db-shm", "attachments"} {
		if err := os.RemoveAll(filepath.Join(dir, n)); err != nil {
			return err
		}
	}
	return nil
}

// undoCopy deletes the files a move copied into a folder, and its mark.
func undoCopy(dir string, names []string) {
	for _, n := range names {
		os.RemoveAll(filepath.Join(dir, n))
	}
	os.Remove(filepath.Join(dir, moveMark))
}

// dropMoved deletes the files of a cache moved into dir where they were,
// then the move's mark. What it could not delete it tries again as Fumi
// next starts.
func dropMoved(dir string) {
	mark := filepath.Join(dir, moveMark)
	b, err := os.ReadFile(mark)
	if err != nil {
		return
	}
	from := string(b)
	for _, n := range cacheFiles {
		if err := os.RemoveAll(filepath.Join(from, n)); err != nil {
			log.Printf("cache: %v", err)
			return
		}
	}
	os.Remove(from) // when nothing else is in it
	os.Remove(mark)
}

// cacheFree tells whether a folder has none of the cache's files.
func cacheFree(dir string) error {
	for _, n := range cacheFiles {
		if _, err := os.Lstat(filepath.Join(dir, n)); err == nil {
			return fmt.Errorf("%s holds %s already", dir, n)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// cacheTarget is the folder the cache goes into when the user picks dir:
// dir itself when it is empty, else a folder Fumi in it, so that the
// cache's files never mix with others.
func cacheTarget(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return dir
	}
	return filepath.Join(dir, "Fumi")
}

// within tells whether path is dir or a folder inside it. Windows and macOS
// do not tell names apart by case.
func within(path, dir string) bool {
	rel, err := filepath.Rel(strings.ToLower(dir), strings.ToLower(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// cacheRefusal says why the cache cannot move to dir, "" when it can.
func (a *App) cacheRefusal(dir string) string {
	if dir == a.cacheDir || dir == a.defaultCache {
		return ""
	}
	for _, d := range []string{a.dataDir, a.cacheDir} {
		if d != "" && (within(dir, d) || within(d, dir)) {
			return locales.CacheTargetOwn()
		}
	}
	if cacheFree(dir) != nil {
		return locales.CacheTargetTaken(dir)
	}
	return ""
}

// moveCacheTo has the cache move to dir, "" for the default folder, as
// Fumi next starts.
func (a *App) moveCacheTo(dir string) {
	st := a.settings
	if dir == a.defaultCache {
		dir = ""
	}
	st.CacheDir = dir
	st.CacheFrom = a.cacheDir
	if dir == a.cacheDir || dir == "" && a.cacheDir == a.defaultCache {
		st.CacheFrom = ""
	}
	a.saveSettings()
}

// cacheSettings says where the cache is and how much room it takes, and
// how much of the mail's bodies it keeps.
func (a *App) cacheSettings() {
	kit.Heading(locales.CacheTitle())
	a.measureCache()
	kit.Panel(func() {
		ui.DynamicOn(func() [2]string { st := a.shownSettings.Get(); return [2]string{st.CacheDir, st.CacheFrom} }, func(at [2]string) {
			detail := a.cacheDir
			if at[1] != "" {
				to := at[0]
				if to == "" {
					to = a.defaultCache
				}
				detail = locales.CacheMoving(to)
			}
			kit.SettingRow(locales.CacheLocation(), detail, func() {
				kit.Button(locales.CacheOpen()).Key("open-cache").OnClick(func() {
					if err := mygo.Shell.OpenPath(a.cacheDir); err != nil {
						a.fail(func() string { return errorText(err) })
					}
				})
				if a.About.Portable {
					return
				}
				if at[1] != "" {
					kit.Button(locales.CacheRestart()).Key("restart").OnClick(func() { mygo.App.Relaunch() })
				}
				kit.Button(locales.CacheChange()).Key("change-cache").OnClick(a.pickCacheDir)
				if at[0] != "" {
					kit.Button(locales.CacheDefault()).Key("default-cache").OnClick(func() { a.moveCacheTo("") })
				}
			}).Key("cache-location")
		})
		ui.DynamicOn(a.usage.Get, func(use cacheUse) {
			detail, size := "", locales.Loading()
			if use.measured {
				size = kit.Size(use.bytes)
				if !use.oldest.IsZero() {
					detail = locales.CacheOldest(formatDate(use.oldest, "yMMMd"))
				}
			}
			kit.SettingRow(locales.CacheUsage(), detail, func() {
				kit.Muted(size)
			}).Key("cache-usage")
		})
		keepLabels := []string{locales.CacheKeepAll(), locales.CacheKeepYear(), locales.CacheKeepMonths(6), locales.CacheKeepMonths(3)}
		keep := ui.NewSignal(keepLabels[max(slices.Index(keepChoices, a.settings.KeepDays), 0)])
		kit.SettingRow(locales.CacheKeep(), locales.CacheKeepNote(), func() {
			kit.Select(keep, keepLabels, func() {
				a.settings.KeepDays = keepChoices[slices.Index(keepLabels, keep.Peek())]
				a.setTrim()
			}).Key("keep").Label(locales.CacheKeep())
		}).Key("cache-keep")
		limitLabels := []string{locales.CacheLimitNone()}
		for _, n := range limitChoices[1:] {
			limitLabels = append(limitLabels, kit.Size(n))
		}
		limit := ui.NewSignal(limitLabels[max(slices.Index(limitChoices, a.settings.CacheLimit), 0)])
		kit.SettingRow(locales.CacheLimit(), locales.CacheLimitNote(), func() {
			kit.Select(limit, limitLabels, func() {
				a.settings.CacheLimit = limitChoices[slices.Index(limitLabels, limit.Peek())]
				a.setTrim()
			}).Key("limit").Label(locales.CacheLimit())
		}).Key("cache-limit")
	})
}

// pickCacheDir asks for the folder to move the cache to.
func (a *App) pickCacheDir() {
	parent := a.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: parent, Title: locales.CacheChooseTitle(), Directory: true, CreateDirectories: true})
		if err != nil || len(paths) == 0 {
			return
		}
		dir := cacheTarget(paths[0])
		a.post(func() {
			if why := a.cacheRefusal(dir); why != "" {
				a.fail(func() string { return why })
				return
			}
			a.moveCacheTo(dir)
		})
	}()
}
