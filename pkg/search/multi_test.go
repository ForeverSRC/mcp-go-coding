package search

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/protocol"
)

type stubSearcher struct {
	results []Result
	err     error
}

func (s stubSearcher) Search(context.Context, string, Options) ([]Result, error) {
	return s.results, s.err
}

type stubChangeAware struct {
	stubSearcher
	mu     sync.Mutex
	events []protocol.FileEvent
}

func (s *stubChangeAware) ApplyFileChanges(_ context.Context, changes []protocol.FileEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, changes...)
	return nil
}

func (s *stubChangeAware) Events() []protocol.FileEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.FileEvent, len(s.events))
	copy(out, s.events)
	return out
}

func TestMultiSearcher_MergesAndRanksByScore(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	m := NewMultiSearcher([]RootedSearcher{
		{Root: dirA, Searcher: stubSearcher{results: []Result{{File: "a.go", Symbol: "A", Score: 0.5}}}},
		{Root: dirB, Searcher: stubSearcher{results: []Result{{File: "b.go", Symbol: "B", Score: 0.9}}}},
	})

	got, err := m.Search(context.Background(), "q", Options{TopK: 10})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 results, got %d", len(got))
	}
	if got[0].Score != 0.9 {
		t.Fatalf("expected highest score first, got %v", got[0].Score)
	}
}

func TestMultiSearcher_TopKCap(t *testing.T) {
	dir := t.TempDir()
	var results []Result
	for i := 0; i < 5; i++ {
		results = append(results, Result{File: "f.go", Score: float64(i)})
	}
	m := NewMultiSearcher([]RootedSearcher{{Root: dir, Searcher: stubSearcher{results: results}}})

	got, err := m.Search(context.Background(), "q", Options{TopK: 2})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 results, got %d", len(got))
	}
}

func TestMultiSearcher_ApplyFileChangesRoutesByRoot(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	caA := &stubChangeAware{}
	caB := &stubChangeAware{}
	m := NewMultiSearcher([]RootedSearcher{
		{Root: dirA, Searcher: caA},
		{Root: dirB, Searcher: caB},
	})

	changes := []protocol.FileEvent{
		{URI: "file://" + filepath.Join(dirA, "a.go"), Type: protocol.FileChanged},
		{URI: "file://" + filepath.Join(dirB, "b.go"), Type: protocol.FileChanged},
		{URI: "file:///nowhere/x.go", Type: protocol.FileChanged},
	}
	if err := m.ApplyFileChanges(context.Background(), changes); err != nil {
		t.Fatalf("ApplyFileChanges: %v", err)
	}
	if len(caA.Events()) != 1 {
		t.Fatalf("expected 1 event in A, got %d", len(caA.Events()))
	}
	if len(caB.Events()) != 1 {
		t.Fatalf("expected 1 event in B, got %d", len(caB.Events()))
	}
}

func TestMultiSearcher_RootPrefixGuard(t *testing.T) {
	dirA := t.TempDir() // e.g. /tmp/xxx
	// Build a sibling dir whose name is a prefix-extension of dirA to verify the
	// separator guard: a file under /tmp/xxx-extra must not route to dirA.
	dirASibling := filepath.Join(filepath.Dir(dirA), filepath.Base(dirA)+"-extra")
	caA := &stubChangeAware{}
	m := NewMultiSearcher([]RootedSearcher{
		{Root: dirA, Searcher: caA},
	})

	changes := []protocol.FileEvent{
		{URI: "file://" + filepath.Join(dirASibling, "c.go"), Type: protocol.FileChanged},
	}
	if err := m.ApplyFileChanges(context.Background(), changes); err != nil {
		t.Fatalf("ApplyFileChanges: %v", err)
	}
	if len(caA.Events()) != 0 {
		t.Fatalf("expected 0 events routed to A, got %d", len(caA.Events()))
	}
}
