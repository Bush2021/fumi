package app

import (
	"context"
	"sync"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
)

// fakeEngine stands for an account's engine, keeping what it is asked.
type fakeEngine struct {
	mu    sync.Mutex
	parts map[string][]byte // by part name
	sent  [][]byte
	kicks int
}

var _ backend.Engine = (*fakeEngine)(nil)

func (h *harness) fake() *fakeEngine {
	f := &fakeEngine{parts: map[string][]byte{}}
	h.engines["a"] = &running{engine: f, cancel: func() {}}
	return f
}

func (f *fakeEngine) Run(ctx context.Context) { <-ctx.Done() }
func (f *fakeEngine) Wake()                   {}
func (f *fakeEngine) Kick() {
	f.mu.Lock()
	f.kicks++
	f.mu.Unlock()
}
func (f *fakeEngine) FetchBody(context.Context, store.Message) error { return nil }
func (f *fakeEngine) FetchPart(_ context.Context, _ store.Message, p mailmime.Part) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.parts[p.Name], nil
}
func (f *fakeEngine) SaveDraft(context.Context, string, []byte) error { return nil }
func (f *fakeEngine) DiscardDraft(context.Context, string) error      { return nil }
func (f *fakeEngine) Send(_ context.Context, _ string, _ []string, raw, _ []byte) error {
	f.mu.Lock()
	f.sent = append(f.sent, raw)
	f.mu.Unlock()
	return nil
}
func (f *fakeEngine) KeepSent(context.Context, []byte) error { return nil }
