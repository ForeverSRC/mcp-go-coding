package federation

import (
	"context"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/protocol"
)

// SymbolSearchOpts controls federation-wide workspace symbol search.
type SymbolSearchOpts struct {
	// TopK caps the number of returned symbols. Defaults to 50 when <= 0.
	TopK int

	// ExcludeTests drops symbols declared in _test.go files. P0 default is
	// true; callers must set it explicitly (no zero-value magic) so the
	// behaviour is always visible at the call site.
	ExcludeTests bool
}

// EnrichedSymbol is a workspace symbol annotated with the module that owns it,
// so callers can tell which repository a hit came from in a federated setup.
type EnrichedSymbol struct {
	protocol.SymbolInformation
	ModuleRoot string `json:"module_root"`
	ModuleName string `json:"module_name"`
}

// defaultSymbolTopK is the P0 hard cap on returned symbols.
const defaultSymbolTopK = 50

// SearchAllModules queries every registered module's gopls in parallel and
// merges the results. A single module that fails to start or errors on query is
// skipped without aborting the whole search — the call is best-effort. The
// boolean indicates whether the merged set exceeded TopK and was truncated.
func SearchAllModules(ctx context.Context, registry *Registry, query string, opts SymbolSearchOpts) ([]EnrichedSymbol, bool, error) {
	if registry == nil {
		return nil, false, nil
	}

	if opts.TopK <= 0 {
		opts.TopK = defaultSymbolTopK
	}

	modules := registry.AllClients()

	type moduleResult struct {
		symbols []protocol.SymbolInformation
		root    string
		name    string
	}
	results := make([]moduleResult, len(modules))

	g, gctx := errgroup.WithContext(ctx)
	for i, m := range modules {
		i, m := i, m
		g.Go(func() error {
			cli, _, err := registry.ClientForRoot(gctx, m.Root)
			if err != nil {
				// Best-effort: record nothing for this module and let
				// siblings continue. errgroup does not cancel on this nil.
				return nil
			}
			syms, err := cli.WorkspaceSymbols(gctx, query)
			if err != nil {
				return nil
			}
			results[i] = moduleResult{symbols: syms, root: m.Root, name: m.Name}
			return nil
		})
	}
	_ = g.Wait()

	var merged []EnrichedSymbol
	for _, mr := range results {
		for _, s := range mr.symbols {
			if shouldExcludeSymbol(s, opts.ExcludeTests) {
				continue
			}
			merged = append(merged, EnrichedSymbol{
				SymbolInformation: s,
				ModuleRoot:        mr.root,
				ModuleName:        mr.name,
			})
		}
	}

	sortSymbols(merged, query)

	truncated := len(merged) > opts.TopK
	if truncated {
		merged = merged[:opts.TopK]
	}
	return merged, truncated, nil
}

// shouldExcludeSymbol applies the P0 default filters: cached modules under
// /pkg/mod/, vendored sources under /vendor/, and (optionally) _test.go files.
func shouldExcludeSymbol(s protocol.SymbolInformation, excludeTests bool) bool {
	uri := s.Location.URI
	if strings.Contains(uri, "/pkg/mod/") {
		return true
	}
	if strings.Contains(uri, "/vendor/") {
		return true
	}
	if excludeTests && strings.HasSuffix(uri, "_test.go") {
		return true
	}
	return false
}

// rankSymbol scores a symbol against the query: 0 exact name, 1 prefix, 2
// substring, 3 otherwise. Lower is better. This is the P0 heuristic; P2 will
// refine with kind weights and same-package boost.
func rankSymbol(s EnrichedSymbol, query string) int {
	name := strings.ToLower(s.Name)
	q := strings.ToLower(query)
	switch {
	case name == q:
		return 0
	case strings.HasPrefix(name, q):
		return 1
	case strings.Contains(name, q):
		return 2
	default:
		return 3
	}
}

// sortSymbols orders results by relevance rank then name for deterministic
// output using a stable insertion sort.
func sortSymbols(syms []EnrichedSymbol, query string) {
	for i := 1; i < len(syms); i++ {
		for j := i; j > 0; j-- {
			ri, rj := rankSymbol(syms[j-1], query), rankSymbol(syms[j], query)
			if ri < rj || (ri == rj && syms[j-1].Name <= syms[j].Name) {
				break
			}
			syms[j-1], syms[j] = syms[j], syms[j-1]
		}
	}
}
