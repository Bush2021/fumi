package mailout

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Item is a message in the outbox.
type Item struct {
	ID      string
	Account string
	From    string
	Rcpt    []string
	Subject string
	Created time.Time
	// Sent is a message the server took; its copy for the Sent mailbox
	// waits to be appended.
	Sent bool
	// Err is why the last try failed; Stuck, that it fails until the user
	// changes something and tries again.
	Err   string
	Stuck bool
	// Answers is the cache's ID of the message replied to, flagged
	// answered once this one is sent.
	Answers int64
	// Due is when it may be sent: a few seconds after the user sent it,
	// for them to take it back, or the time they chose. Zero is at once.
	Due time.Time
	// MessageID is the draft's, which stays on disk until the message is
	// sent, so that a message taken back opens again as it was.
	MessageID string
}

// Outbox keeps the messages being sent in a folder of the user's data,
// not in the cache, which may be dropped: each as its item, the message
// sent and the copy for the Sent mailbox.
type Outbox struct {
	dir  string
	mu   sync.Mutex
	busy map[string]bool // the items being sent
}

func OpenOutbox(dir string) (*Outbox, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Outbox{dir: dir, busy: map[string]bool{}}, nil
}

func (o *Outbox) path(id, ext string) string { return filepath.Join(o.dir, id+ext) }

// Add keeps a message to send, raw as it is sent and copy as it is kept.
// With hold above zero the message is due that long after it is kept,
// however long writing it took.
func (o *Outbox) Add(it Item, raw, copy []byte, hold time.Duration) (Item, error) {
	var b [8]byte
	rand.Read(b[:])
	it.ID = hex.EncodeToString(b[:])
	it.Created = time.Now()
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := writeFile(o.path(it.ID, ".eml"), raw); err != nil {
		return it, err
	}
	if err := writeFile(o.path(it.ID, ".sent.eml"), copy); err != nil {
		return it, err
	}
	if hold > 0 {
		it.Due = time.Now().Add(hold)
	}
	return it, o.save(it)
}

// Save writes an item as it is now.
func (o *Outbox) Save(it Item) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.save(it)
}

func (o *Outbox) save(it Item) error {
	b, err := json.MarshalIndent(it, "", "\t")
	if err != nil {
		return err
	}
	// The item last: a folder with an item has its messages.
	return writeFile(o.path(it.ID, ".json"), b)
}

// List returns the items, the oldest first.
func (o *Outbox) List() ([]Item, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	names, err := os.ReadDir(o.dir)
	if err != nil {
		return nil, err
	}
	var items []Item
	for _, n := range names {
		if !strings.HasSuffix(n.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(o.dir, n.Name()))
		if err != nil {
			return nil, err
		}
		var it Item
		if json.Unmarshal(b, &it) == nil {
			items = append(items, it)
		}
	}
	slices.SortFunc(items, func(a, b Item) int { return a.Created.Compare(b.Created) })
	return items, nil
}

// Claim marks an item as being sent, which Cancel leaves alone until
// Release; false when it was taken back.
func (o *Outbox) Claim(id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, err := os.Stat(o.path(id, ".json")); err != nil {
		return false
	}
	o.busy[id] = true
	return true
}

func (o *Outbox) Release(id string) {
	o.mu.Lock()
	delete(o.busy, id)
	o.mu.Unlock()
}

// Cancel takes back an item neither being sent nor sent, and returns it;
// false when it is too late.
func (o *Outbox) Cancel(id string) (Item, bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	it, err := o.item(id)
	if errors.Is(err, os.ErrNotExist) {
		return it, false, nil
	}
	if err != nil || o.busy[id] || it.Sent {
		return it, false, err
	}
	return it, true, o.remove(id)
}

// Item reads an item.
func (o *Outbox) Item(id string) (Item, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.item(id)
}

func (o *Outbox) item(id string) (Item, error) {
	var it Item
	b, err := os.ReadFile(o.path(id, ".json"))
	if err == nil {
		err = json.Unmarshal(b, &it)
	}
	return it, err
}

// Raw returns the message to send.
func (o *Outbox) Raw(id string) ([]byte, error) { return os.ReadFile(o.path(id, ".eml")) }

// Copy returns the message to keep in the Sent mailbox.
func (o *Outbox) Copy(id string) ([]byte, error) { return os.ReadFile(o.path(id, ".sent.eml")) }

// Remove forgets an item, sent and kept, or given up.
func (o *Outbox) Remove(id string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.remove(id)
}

func (o *Outbox) remove(id string) error {
	var errs []error
	for _, ext := range []string{".json", ".eml", ".sent.eml"} {
		if err := os.Remove(o.path(id, ext)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func writeFile(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
