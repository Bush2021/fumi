package app

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/store"
)

// trimCache drops the bodies older than kept, then the earliest while the
// cache is over its limit, but never those of the last 30 days.
func TestTrimCache(t *testing.T) {
	h := newHarness(t, false)
	dir := t.TempDir()
	now := time.Now()
	if n, err := trimCache(h.store, dir, trimPolicy{keepDays: 1}, now); err != nil || n != 0 {
		t.Fatalf("mail of the last days trimmed: %d, %v", n, err)
	}
	later := now.Add(60 * 24 * time.Hour)
	kept, _ := h.store.BodiesBefore(later)
	if len(kept) != 3 {
		t.Fatalf("bodies %v", kept)
	}
	if err := os.MkdirAll(filepath.Join(dir, "attachments", "1"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Over a limit, the earliest goes first, until the cache fits.
	if err := os.WriteFile(filepath.Join(dir, "mail.db"), make([]byte, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := trimCache(h.store, dir, trimPolicy{limit: 100 - kept[0].Bytes}, later)
	if err != nil || n != 1 {
		t.Fatalf("over the limit: %d, %v", n, err)
	}
	if _, ok, _ := h.store.Body(kept[0].ID); ok {
		t.Error("the earliest body stayed")
	}
	if _, ok, _ := h.store.Body(kept[1].ID); !ok {
		t.Error("a body went though the cache fit")
	}
	if n, err := trimCache(h.store, dir, trimPolicy{keepDays: 45}, later); err != nil || n != 2 {
		t.Fatalf("older than kept: %d, %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "attachments", "1")); kept[0].ID == 1 && err == nil {
		t.Error("the files opened from a message stayed")
	}
}

// Over a limit, the files opened from a message count as freed with its
// body, so no more bodies go than the limit asks.
func TestTrimCountsFiles(t *testing.T) {
	h := newHarness(t, false)
	dir := t.TempDir()
	later := time.Now().Add(60 * 24 * time.Hour)
	kept, _ := h.store.BodiesBefore(later)
	if len(kept) < 2 {
		t.Fatalf("bodies %v", kept)
	}
	files := filepath.Join(dir, "attachments", strconv.FormatInt(kept[0].ID, 10))
	os.MkdirAll(files, 0o700)
	os.WriteFile(filepath.Join(files, "a.pdf"), make([]byte, 500), 0o600)
	os.WriteFile(filepath.Join(dir, "mail.db"), make([]byte, 100), 0o600)
	n, err := trimCache(h.store, dir, trimPolicy{limit: 100 - kept[0].Bytes}, later)
	if err != nil || n != 1 {
		t.Fatalf("dropped %d, %v", n, err)
	}
	if _, ok, _ := h.store.Body(kept[1].ID); !ok {
		t.Error("a second body went though the first one's files made room")
	}
}

// Policies changed while the trimmer is busy leave it the latest.
func TestSetTrimKeepsLatest(t *testing.T) {
	h := newHarness(t, false)
	h.settings.KeepDays = 365
	h.setTrim()
	h.settings.KeepDays = 91
	h.setTrim()
	if p := <-h.trimKick; p.keepDays != 91 {
		t.Errorf("the trimmer gets %+v", p)
	}
}

// RemoveMovedCache deletes the cache from the folders the user chose,
// and leaves the files there that are not the cache's.
func TestRemoveMovedCache(t *testing.T) {
	data, to, from := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "Fumi")
	newCache(t, to)
	os.MkdirAll(from, 0o700)
	os.WriteFile(filepath.Join(from, "mail.db"), []byte("db"), 0o600)
	os.WriteFile(filepath.Join(from, moveMark), []byte(to), 0o600)
	s, err := config.LoadSettings(data)
	if err != nil {
		t.Fatal(err)
	}
	s.CacheDir, s.CacheFrom = to, from
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if err := RemoveMovedCache(data); err != nil {
		t.Fatal(err)
	}
	for _, n := range cacheFiles {
		if exists(filepath.Join(to, n)) {
			t.Errorf("%s stayed", n)
		}
	}
	if !exists(filepath.Join(to, "accounts.json")) {
		t.Error("a file not the cache's went")
	}
	if exists(from) {
		t.Error("the emptied folder stayed")
	}
}

// newCache makes a cache of Fumi's in dir, with a file opened from a
// message and one that is not the cache's.
func newCache(t *testing.T, dir string) {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	os.MkdirAll(filepath.Join(dir, "attachments", "7"), 0o700)
	os.WriteFile(filepath.Join(dir, "attachments", "7", "a.pdf"), []byte("pdf"), 0o600)
	// As the folder of the settings, or the default one with MyGo's files.
	os.WriteFile(filepath.Join(dir, "accounts.json"), []byte("{}"), 0o600)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// moveCache copies a cache's files into another folder, and dropMoved then
// deletes them where they were; other files of both stay. Into a folder
// that has a file of a cache, it copies nothing.
func TestMoveCache(t *testing.T) {
	from, to := t.TempDir(), filepath.Join(t.TempDir(), "Fumi")
	newCache(t, from)
	if err := moveCache(from, to); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(to, "attachments", "7", "a.pdf")); string(b) != "pdf" {
		t.Errorf("attachment %q", b)
	}
	checkReceived(t, filepath.Join(to, "attachments", "7", "a.pdf"))
	if exists(filepath.Join(to, "accounts.json")) {
		t.Error("a file not of the cache moved")
	}
	if !exists(filepath.Join(from, "mail.db")) {
		t.Error("the cache went before the settings name its new folder")
	}
	dropMoved(to)
	if exists(filepath.Join(from, "mail.db")) || exists(filepath.Join(from, "attachments")) || exists(filepath.Join(to, moveMark)) {
		t.Error("the old files or the mark stayed")
	}
	if !exists(filepath.Join(from, "accounts.json")) {
		t.Error("a file not of the cache went")
	}

	other := t.TempDir()
	newCache(t, other)
	if err := moveCache(other, to); err == nil {
		t.Error("moved over a cache")
	}
	if !exists(filepath.Join(other, "mail.db")) || exists(filepath.Join(to, moveMark)) {
		t.Error("a refused move changed something")
	}
}

// A copy that does not open as a cache goes, and the cache stays.
func TestMoveCacheBadCopy(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(from, "mail.db"), []byte("not a database"), 0o600)
	os.MkdirAll(filepath.Join(from, "attachments", "7"), 0o700)
	if err := moveCache(from, to); err == nil {
		t.Fatal("moved a cache that does not open")
	}
	for _, n := range []string{"mail.db", "attachments", moveMark} {
		if exists(filepath.Join(to, n)) {
			t.Errorf("%s stayed in the new folder", n)
		}
	}
	if !exists(filepath.Join(from, "mail.db")) {
		t.Error("the cache went")
	}
}

// A move a crash cut short is made again, or its old files deleted.
func TestMoveCacheCrash(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	newCache(t, from)
	// Cut short while copying: a part of mail.db and the mark.
	os.WriteFile(filepath.Join(to, moveMark), []byte(from), 0o600)
	os.WriteFile(filepath.Join(to, "mail.db"), []byte("part"), 0o600)
	if err := moveCache(from, to); err != nil {
		t.Fatal(err)
	}
	if st, err := store.OpenReadOnly(filepath.Join(to, "mail.db")); err != nil {
		t.Fatalf("the copy: %v", err)
	} else {
		st.Close()
	}
	// Cut short while deleting the old files.
	os.RemoveAll(filepath.Join(from, "mail.db"))
	dropMoved(to)
	if exists(filepath.Join(from, "attachments")) || exists(filepath.Join(to, moveMark)) {
		t.Error("the old files or the mark stayed")
	}
}

// As Fumi starts, the cache moves where the user asked, and the settings
// name the new folder; a move that fails leaves the cache and the settings
// where they were.
func TestPlaceCache(t *testing.T) {
	data, def, chosen := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "Fumi")
	newCache(t, def)
	settings, err := config.LoadSettings(data)
	if err != nil {
		t.Fatal(err)
	}
	settings.CacheDir, settings.CacheFrom = chosen, def
	cache, failed, err := placeCache(settings, def)
	if err != nil || cache != chosen || failed != "" {
		t.Fatalf("placed in %q, failed %q: %v", cache, failed, err)
	}
	saved, _ := config.LoadSettings(data)
	if saved.CacheDir != chosen || saved.CacheFrom != "" || exists(filepath.Join(def, "mail.db")) {
		t.Errorf("after the move: %+v", saved)
	}

	// Back to the default folder, which has a cache meanwhile.
	newCache(t, def)
	settings.CacheDir, settings.CacheFrom = "", chosen
	cache, failed, err = placeCache(settings, def)
	if err == nil || cache != chosen || failed != def {
		t.Fatalf("placed in %q, failed %q: %v", cache, failed, err)
	}
	saved, _ = config.LoadSettings(data)
	if saved.CacheDir != chosen || saved.CacheFrom != "" || !exists(filepath.Join(chosen, "mail.db")) {
		t.Errorf("after a refused move: %+v", saved)
	}
}

// The cache goes into neither the folder of the settings nor its own, nor
// a folder that has a cache already.
func TestCacheRefusal(t *testing.T) {
	root := t.TempDir()
	a := &App{dataDir: filepath.Join(root, "Roaming", "Fumi"), cacheDir: filepath.Join(root, "Local", "Fumi"), defaultCache: filepath.Join(root, "Local", "Fumi")}
	os.MkdirAll(a.dataDir, 0o700)
	os.WriteFile(filepath.Join(a.dataDir, "accounts.json"), []byte("{}"), 0o600)
	taken := filepath.Join(root, "taken")
	os.MkdirAll(taken, 0o700)
	os.WriteFile(filepath.Join(taken, "mail.db"), nil, 0o600)
	for dir, refused := range map[string]bool{
		cacheTarget(filepath.Join(root, "Roaming")): true,
		cacheTarget(a.dataDir):                      true,
		strings.ToUpper(a.dataDir):                  true,
		filepath.Join(a.cacheDir, "sub"):            true,
		root:                                        true,
		taken:                                       true,
		a.defaultCache:                              false,
		filepath.Join(root, "D", "Mail"):            false,
	} {
		if got := a.cacheRefusal(dir) != ""; got != refused {
			t.Errorf("%s: refused %v", dir, got)
		}
	}
}

// Settings says where the cache is and what it takes, and keeps how much
// of the mail it holds.
func TestCacheSettings(t *testing.T) {
	h := newHarness(t, false)
	h.nav.Set(navSettings)
	h.settle()
	h.tt.Advance(time.Second)
	h.settle()
	for _, want := range []string{"邮件缓存", h.cacheDir, "占用空间", "保留邮件正文", "空间上限"} {
		if !h.tt.HasText(want) {
			t.Fatalf("no %q: %q", want, h.tt.Texts())
		}
	}
	for range 20 {
		h.tt.Scroll(ui.Point{X: 700, Y: 400}, 0, 400)
		h.tt.Frame()
	}
	if err := h.tt.Click("保留邮件正文"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	// On macOS the choices are a menu.
	if err := h.tt.Click("3 个月"); err != nil {
		if err := h.tt.ChooseMenuItem("3 个月"); err != nil {
			t.Fatalf("%v: %q", err, h.tt.Texts())
		}
	}
	h.settle()
	if h.settings.KeepDays != 91 {
		t.Errorf("kept %d days", h.settings.KeepDays)
	}
	h.shot(t, "cache")
	h.moveCacheTo(filepath.Join(t.TempDir(), "Fumi"))
	h.settle()
	if h.settings.CacheFrom != h.cacheDir || !h.tt.HasText("立即重启") {
		t.Errorf("no move asked: %+v %q", h.settings.CacheFrom, h.tt.Texts())
	}
	h.moveCacheTo(h.cacheDir)
	h.settle()
	if h.settings.CacheFrom != "" {
		t.Errorf("a move back to the cache's folder stays asked: %q", h.settings.CacheFrom)
	}
}

// Giving up a cache that cannot be read deletes the mail and the files
// opened from it, and nothing else in the folder.
func TestForgetMail(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "mail.db"), []byte("not a database"), 0o600)
	os.WriteFile(filepath.Join(dir, "mail.db-wal"), nil, 0o600)
	for _, d := range []string{"attachments", "calendars"} {
		os.MkdirAll(filepath.Join(dir, d, "7"), 0o700)
	}
	if _, err := store.Open(filepath.Join(dir, "mail.db")); !errors.Is(err, store.ErrDamaged) {
		t.Fatal(err)
	}
	if err := forgetMail(dir); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(dir, "attachments")) || !exists(filepath.Join(dir, "calendars")) {
		t.Error("attachments stayed, or calendars went")
	}
	st, err := store.Open(filepath.Join(dir, "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
}
