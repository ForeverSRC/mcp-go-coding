package fs

import (
	"context"
	"log/slog"
)

// ModuleWatch pairs a module root with the notifier that should receive file
// changes for files under that root. One *Watcher is created per entry.
type ModuleWatch struct {
	Root     string
	Notifier Notifier
}

// MultiWatcher runs one *Watcher per federated module so each module's gopls
// receives change events only for its own files. A single watcher failing to
// start (e.g. unreadable root) is logged and skipped without stopping the
// others.
type MultiWatcher struct {
	modules []ModuleWatch
	logger  *slog.Logger
}

// NewMultiWatcher builds a watcher spanning the given modules.
func NewMultiWatcher(modules []ModuleWatch) *MultiWatcher {
	return &MultiWatcher{
		modules: modules,
		logger:  slog.Default().With("component", "fs_multi_watcher"),
	}
}

// WithLogger replaces the default logger.
func (m *MultiWatcher) WithLogger(logger *slog.Logger) *MultiWatcher {
	m.logger = logger
	return m
}

// Run launches one watcher goroutine per module and blocks until ctx is
// cancelled. Each watcher is responsible for its own debounce loop; this method
// only coordinates their lifetimes.
func (m *MultiWatcher) Run(ctx context.Context) {
	if len(m.modules) == 0 {
		return
	}

	done := make(chan struct{}, len(m.modules))
	for _, mod := range m.modules {
		mod := mod
		go func() {
			defer func() { done <- struct{}{} }()
			w := NewWatcher(mod.Root, mod.Notifier).WithLogger(m.logger)
			w.Run(ctx)
		}()
	}

	for i := 0; i < len(m.modules); i++ {
		select {
		case <-ctx.Done():
			return
		case <-done:
		}
	}
}
