package search

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/protocol"
)

// RootedSearcher pairs a searcher with the on-disk root it covers, so a
// MultiSearcher can route file-change events to the owning backend.
type RootedSearcher struct {
	Root     string
	Searcher Searcher
}

// changeAwareRooted is a RootedSearcher whose backend can apply file changes.
// Detected at construction time so ApplyFileChanges can skip static backends.
type changeAwareRooted struct {
	Root    string
	Backend ChangeAwareSearcher
}

// MultiSearcher fans a query out across several rooted searchers (one per Go
// module in federation mode), merges results by score, and routes file-change
// events to the backend whose root owns the changed file.
type MultiSearcher struct {
	static  []RootedSearcher
	aware   []changeAwareRooted
	awareMu sync.Mutex
}

var _ Searcher = (*MultiSearcher)(nil)
var _ ChangeAwareSearcher = (*MultiSearcher)(nil)

// NewMultiSearcher builds a federated searcher from rooted backends. Backends
// that implement ChangeAwareSearcher participate in ApplyFileChanges routing;
// others are queried read-only.
func NewMultiSearcher(backends []RootedSearcher) *MultiSearcher {
	m := &MultiSearcher{}
	for _, b := range backends {
		if ca, ok := b.Searcher.(ChangeAwareSearcher); ok {
			m.aware = append(m.aware, changeAwareRooted{Root: b.Root, Backend: ca})
		} else {
			m.static = append(m.static, b)
		}
	}
	return m
}

// Search fans the query out to every backend in parallel, merges all hits, and
// returns the top-K by score (descending). A per-backend error is logged into
// the result set as nothing from that backend; the overall call only errors
// when the context is cancelled.
func (m *MultiSearcher) Search(ctx context.Context, query string, opts Options) ([]Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.TopK <= 0 {
		opts.TopK = 10
	}

	all := m.snapshots()
	if len(all) == 0 {
		return nil, nil
	}

	type result struct {
		hits []Result
	}
	results := make([]result, len(all))

	var wg sync.WaitGroup
	for i, s := range all {
		i, s := i, s
		wg.Add(1)
		go func() {
			defer wg.Done()
			if hits, err := s.Search(ctx, query, opts); err == nil {
				results[i].hits = hits
			}
		}()
	}
	wg.Wait()

	var merged []Result
	for _, r := range results {
		merged = append(merged, r.hits...)
	}

	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].Score != merged[j].Score {
			return merged[i].Score > merged[j].Score
		}
		return merged[i].File < merged[j].File
	})

	if len(merged) > opts.TopK {
		merged = merged[:opts.TopK]
	}
	return merged, nil
}

// ApplyFileChanges routes each file event to the backend whose root owns it.
// Events that match no backend are dropped silently (e.g. files outside all
// federated modules). Only backends implementing ChangeAwareSearcher receive
// events.
func (m *MultiSearcher) ApplyFileChanges(ctx context.Context, changes []protocol.FileEvent) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	m.awareMu.Lock()
	backends := append([]changeAwareRooted(nil), m.aware...)
	m.awareMu.Unlock()

	if len(backends) == 0 {
		return nil
	}

	// Bucket events by owning backend root.
	buckets := make(map[string][]protocol.FileEvent)
	for _, ev := range changes {
		root := matchRoot(ev.URI, backends)
		if root == "" {
			continue
		}
		buckets[root] = append(buckets[root], ev)
	}

	var firstErr error
	for _, b := range backends {
		events := buckets[b.Root]
		if len(events) == 0 {
			continue
		}
		if err := b.Backend.ApplyFileChanges(ctx, events); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// snapshots returns every backend (static + change-aware) as plain searchers.
func (m *MultiSearcher) snapshots() []Searcher {
	out := make([]Searcher, 0, len(m.static)+len(m.aware))
	for _, s := range m.static {
		out = append(out, s.Searcher)
	}
	for _, a := range m.aware {
		out = append(out, a.Backend)
	}
	return out
}

// matchRoot returns the backend root that owns a file URI (longest prefix),
// or "" when none match. Matching uses on-disk path semantics so a root
// "/repos/service" does not own "/repos/service-a/...".
func matchRoot(uri string, backends []changeAwareRooted) string {
	path := uriToPath(uri)
	path = filepath.Clean(path)

	var best string
	for _, b := range backends {
		if !pathHasRootPrefix(path, b.Root) {
			continue
		}
		if best == "" || len(b.Root) > len(best) {
			best = b.Root
		}
	}
	return best
}

func pathHasRootPrefix(path, root string) bool {
	if path == root {
		return true
	}
	return strings.HasPrefix(path, root+string(os.PathSeparator))
}

// uriToPath converts a file:// URI to a filesystem path. Mirrors the client
// package's URIToPath without importing it (avoids a search→client cycle).
func uriToPath(uri string) string {
	if !strings.HasPrefix(uri, "file://") {
		return uri
	}
	path := strings.TrimPrefix(uri, "file://")
	// Trim leading host-style slash on Windows-style paths (e.g. /C:/...).
	return path
}
