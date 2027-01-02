package scan

import (
	"context"
	"sync"

	"github.com/ffrangit/diskanner/internal/store"
)

// Live owns the index of one interactive scan. Filesystem operations never
// hold its lock. Readers must finish using the index before returning.
type Live struct {
	mu       sync.RWMutex
	session  *Session
	revision uint64
	options  Options
}

func NewLive(opts Options) *Live {
	return &Live{session: &Session{Index: store.NewLive(opts.IndexBudget)}, options: opts}
}

// Run executes the single scan associated with this Live.
func (l *Live) Run(ctx context.Context, path string) (*Session, error) {
	return run(ctx, path, l.session, l, l.options)
}

// Read exposes one coherent revision for the lifetime of read. Copy any
// values needed for filtering, sorting or display outside the callback.
func (l *Live) Read(read func(*Session, uint64)) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	read(l.session, l.revision)
}

func (l *Live) begin() {
	if l != nil {
		l.mu.Lock()
	}
}

func (l *Live) end() {
	if l != nil {
		l.revision++
		l.mu.Unlock()
	}
}
