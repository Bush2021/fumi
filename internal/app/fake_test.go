package app

import (
	"context"
	"fmt"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
)

// fakeEngine stands for an account's engine, keeping what it is asked.
type fakeEngine struct {
	mu     sync.Mutex
	parts  map[string][]byte // by part name
	raw    map[int64][]byte  // whole messages, by ID
	sent   [][]byte
	kicks  int
	wakes  int
	boxes  []string      // what it was asked to do to mailboxes
	hold   chan struct{} // closed, lets DiscardDraft go on
	found  []int64       // what its search finds
	asked  []string      // the searches it was asked
	refuse error         // what Send returns
	// refusePart is what FetchPart returns.
	refusePart error
	// created, when set, is told of the mailboxes it makes.
	created func(parent int64, name string)
	// st, when set, keeps the bodies of raw that FetchBody fetches.
	st *store.Store
}

var _ backend.Engine = (*fakeEngine)(nil)

func (h *harness) fake() *fakeEngine {
	f := &fakeEngine{parts: map[string][]byte{}, raw: map[int64][]byte{}}
	h.engines["a"] = &running{engine: f, cancel: func() {}, status: ui.NewSignal(backend.Status{})}
	h.shownAccounts.Notify()
	return f
}

func (f *fakeEngine) Run(ctx context.Context) { <-ctx.Done() }
func (f *fakeEngine) Wake() {
	f.mu.Lock()
	f.wakes++
	f.mu.Unlock()
}
func (f *fakeEngine) Kick() {
	f.mu.Lock()
	f.kicks++
	f.mu.Unlock()
}
func (f *fakeEngine) FetchBody(_ context.Context, m store.Message) error {
	f.mu.Lock()
	raw := f.raw[m.ID]
	f.mu.Unlock()
	if raw == nil || f.st == nil {
		return nil
	}
	return backend.SaveRaw(f.st, m, raw)
}
func (f *fakeEngine) FetchPart(_ context.Context, _ store.Message, p mailmime.Part) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.parts[p.Name], f.refusePart
}
func (f *fakeEngine) FetchRaw(_ context.Context, m store.Message) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.raw[m.ID], nil
}
func (f *fakeEngine) SaveDraft(_ context.Context, id string, _ []byte) error {
	return f.did("save draft " + id)
}
func (f *fakeEngine) DiscardDraft(_ context.Context, id string) error {
	if f.hold != nil {
		<-f.hold
	}
	return f.did("discard draft " + id)
}
func (f *fakeEngine) Send(_ context.Context, _ string, _ []string, raw, _ []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse != nil {
		return f.refuse
	}
	f.sent = append(f.sent, raw)
	return nil
}
func (f *fakeEngine) KeepSent(context.Context, []byte) error { return nil }
func (f *fakeEngine) CreateMailbox(_ context.Context, parent int64, name string) error {
	if f.created != nil {
		f.created(parent, name)
	}
	return f.did(fmt.Sprint("create ", parent, " ", name))
}
func (f *fakeEngine) RenameMailbox(_ context.Context, id int64, name string) error {
	return f.did(fmt.Sprint("rename ", id, " ", name))
}
func (f *fakeEngine) DeleteMailbox(_ context.Context, id int64) error {
	return f.did(fmt.Sprint("delete ", id))
}

func (f *fakeEngine) Search(_ context.Context, q string) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, q)
	return f.found, nil
}

func (f *fakeEngine) did(s string) error {
	f.mu.Lock()
	f.boxes = append(f.boxes, s)
	f.mu.Unlock()
	return nil
}
