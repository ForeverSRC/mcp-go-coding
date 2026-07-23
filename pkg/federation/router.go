package federation

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/client"
)

// Module represents a discovered Go module and its lazily-started gopls client.
// The registry (see registry.go) owns one Module per discovered root.
type Module struct {
	// Root is the absolute on-disk directory containing the module's go.mod.
	Root string

	// Name is the module path declared in go.mod (e.g. "example.com/modA").
	Name string

	// Client is the lazily-started gopls client for this module. Nil until the
	// first request routes to this module.
	Client client.LSPClient

	// Ready is true once Client has been initialized successfully.
	Ready bool

	// InitErr holds the failure reason when lazy startup failed; empty otherwise.
	InitErr string

	// mu guards the lazy startup of Client so concurrent first-access calls
	// only start one gopls process per module.
	mu sync.Mutex
}

// resolveModule returns the Module whose Root is the longest path prefix of the
// file URI's on-disk path, or nil when no module matches. Matching is order-
// independent: the most specific (longest) matching root wins, so callers need
// not pre-sort modules. A path equals a root or lives beneath it.
func resolveModule(modules []*Module, uri string) *Module {
	path, err := client.URIToPath(uri)
	if err != nil {
		return nil
	}
	path = filepath.Clean(path)

	var best *Module
	for _, m := range modules {
		if !pathHasRootPrefix(path, m.Root) {
			continue
		}
		if best == nil || len(m.Root) > len(best.Root) {
			best = m
		}
	}
	return best
}

// pathHasRootPrefix reports whether path is exactly root or a descendant of it.
// It avoids false matches like root "/repos/service" matching path
// "/repos/service-a/..." by requiring a path separator after the root prefix.
func pathHasRootPrefix(path, root string) bool {
	if path == root {
		return true
	}
	return strings.HasPrefix(path, root+string(os.PathSeparator))
}

// noModuleError builds a descriptive error listing discovered module roots so
// agents can diagnose why a file URI did not route to any module.
func noModuleError(uri string, modules []*Module) error {
	roots := make([]string, 0, len(modules))
	for _, m := range modules {
		roots = append(roots, m.Root)
	}
	detail := "none"
	if len(roots) > 0 {
		detail = strings.Join(roots, ", ")
	}
	return fmt.Errorf("no module found for %q; discovered module roots: %s", uri, detail)
}
