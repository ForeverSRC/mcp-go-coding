package federation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/client"
	"golang.org/x/mod/modfile"
)

// ClientFactory builds and initializes an isolated gopls client for a single
// module root. The factory is responsible for the full startup sequence
// (NewGoplsClient + Initialize, including WithGOWORK("off") so the client
// ignores any meta-root go.work). Injecting the factory keeps the registry
// testable without spinning up real gopls processes.
type ClientFactory func(ctx context.Context, root string) (client.LSPClient, error)

// ModuleStatus is a serializable snapshot of one module's state, used by
// Overview and the workspace/overview resource.
type ModuleStatus struct {
	Root    string `json:"root"`
	Name    string `json:"module"`
	Ready   bool   `json:"ready"`
	InitErr string `json:"init_err,omitempty"`
}

// Registry owns the set of discovered Go modules and their lazily-started gopls
// clients. It routes a file URI to the owning module (longest-root-prefix
// match) and starts that module's gopls on first access. A single module's
// startup failure is recorded on that module alone and never blocks others.
type Registry struct {
	mu            sync.RWMutex
	modules       []*Module // sorted by Root length descending
	byRoot        map[string]*Module
	clientFactory ClientFactory
}

// NewRegistry pre-builds one Module per root (reading go.mod for the module
// path) without starting any gopls. Roots are sorted by path length descending
// so resolveModule's longest-prefix match can short-circuit. Returns an error
// when no roots are supplied or the factory is nil.
func NewRegistry(roots []string, factory ClientFactory) (*Registry, error) {
	if factory == nil {
		return nil, errors.New("federation: client factory is required")
	}
	if len(roots) == 0 {
		return nil, errors.New("federation: no module roots provided")
	}

	// Deduplicate and clean roots before sorting.
	seen := make(map[string]struct{}, len(roots))
	cleaned := make([]string, 0, len(roots))
	for _, r := range roots {
		c := filepath.Clean(r)
		if c == "" {
			continue
		}
		if _, ok := seen[c]; ok {
			continue
		}
		seen[c] = struct{}{}
		cleaned = append(cleaned, c)
	}
	if len(cleaned) == 0 {
		return nil, errors.New("federation: no module roots provided after dedup")
	}

	sort.Slice(cleaned, func(i, j int) bool {
		if len(cleaned[i]) != len(cleaned[j]) {
			return len(cleaned[i]) > len(cleaned[j])
		}
		return cleaned[i] < cleaned[j]
	})

	modules := make([]*Module, 0, len(cleaned))
	byRoot := make(map[string]*Module, len(cleaned))
	for _, root := range cleaned {
		mod := &Module{
			Root: root,
			Name: parseModuleName(root),
		}
		modules = append(modules, mod)
		byRoot[root] = mod
	}

	return &Registry{
		modules:       modules,
		byRoot:        byRoot,
		clientFactory: factory,
	}, nil
}

// ClientForURI returns the lazily-started gopls client for the module owning
// uri, starting it on first access. When no module matches, the error lists
// every discovered root so callers can diagnose routing failures. A startup
// failure is recorded on the matching module and returned, but does not affect
// other modules.
func (r *Registry) ClientForURI(ctx context.Context, uri string) (client.LSPClient, *Module, error) {
	r.mu.RLock()
	mod := resolveModule(r.modules, uri)
	r.mu.RUnlock()

	if mod == nil {
		return nil, nil, noModuleError(uri, r.modules)
	}

	if err := mod.ensureStarted(ctx, r.clientFactory); err != nil {
		return nil, mod, err
	}
	return mod.Client, mod, nil
}

// ClientForRoot returns the lazily-started gopls client for the module at root,
// starting it on first access. Useful when a caller already knows the module
// root (e.g. fan-out symbol search) and does not have a file URI to route by.
func (r *Registry) ClientForRoot(ctx context.Context, root string) (client.LSPClient, *Module, error) {
	r.mu.RLock()
	mod := r.byRoot[filepath.Clean(root)]
	r.mu.RUnlock()

	if mod == nil {
		return nil, nil, fmt.Errorf("no module registered for root %q", root)
	}
	if err := mod.ensureStarted(ctx, r.clientFactory); err != nil {
		return nil, mod, err
	}
	return mod.Client, mod, nil
}

// AllClients returns snapshots of all registered modules in longest-root-first
// order. Clients that have not been accessed yet have Ready == false and a nil
// Client.
func (r *Registry) AllClients() []*Module {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Module, len(r.modules))
	copy(out, r.modules)
	return out
}

// Overview returns a serializable status snapshot for every module.
func (r *Registry) Overview() []ModuleStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ModuleStatus, len(r.modules))
	for i, m := range r.modules {
		out[i] = m.status()
	}
	return out
}

// Close shuts down every successfully-started client. Errors from individual
// modules are collected but never abort the loop, so one stuck gopls does not
// leak the rest.
func (r *Registry) Close(ctx context.Context) error {
	r.mu.RLock()
	modules := make([]*Module, len(r.modules))
	copy(modules, r.modules)
	r.mu.RUnlock()

	var errs []error
	for _, m := range modules {
		m.mu.Lock()
		cli := m.Client
		ready := m.Ready
		m.mu.Unlock()
		if !ready || cli == nil {
			continue
		}
		if err := cli.Close(ctx); err != nil {
			errs = append(errs, fmt.Errorf("close module %q: %w", m.Root, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("registry close errors: %v", errs)
	}
	return nil
}

// ensureStarted lazily creates and initializes the gopls client for this module
// under its own lock, so concurrent first-access calls only start one process.
// A failed startup is recorded in InitErr and replayed to subsequent callers
// without retrying, but other modules remain unaffected.
func (m *Module) ensureStarted(ctx context.Context, factory ClientFactory) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.Ready {
		return nil
	}
	if m.InitErr != "" {
		return errors.New(m.InitErr)
	}

	cli, err := factory(ctx, m.Root)
	if err != nil {
		m.InitErr = err.Error()
		return fmt.Errorf("start gopls for module %q: %w", m.Root, err)
	}
	m.Client = cli
	m.Ready = true
	return nil
}

// status snapshots the module's observable state under its lock.
func (m *Module) status() ModuleStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return ModuleStatus{
		Root:    m.Root,
		Name:    m.Name,
		Ready:   m.Ready,
		InitErr: m.InitErr,
	}
}

// parseModuleName reads go.mod at root and returns the declared module path
// (e.g. "example.com/modA"). Returns "" when the file is missing or malformed;
// the module is still registered, just without a friendly name.
func parseModuleName(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return ""
	}
	f, err := modfile.Parse("", data, nil)
	if err != nil {
		return ""
	}
	if f.Module != nil {
		return f.Module.Mod.Path
	}
	return ""
}
