package federation

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/client"
	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/protocol"
)

// symbolClient is a fakeClient that returns a fixed symbol set, so symbol
// merge/filter/sort can be tested without a real gopls.
type symbolClient struct {
	fakeClient
	symbols []protocol.SymbolInformation
}

func (s *symbolClient) WorkspaceSymbols(ctx context.Context, q string) ([]protocol.SymbolInformation, error) {
	return s.symbols, nil
}

func TestSearchAllModules_MergesAcrossModules(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	writeGoMod(t, dirA, "example.com/modA")
	writeGoMod(t, dirB, "example.com/modB")

	cliA := &symbolClient{symbols: []protocol.SymbolInformation{
		{Name: "Handler", Location: protocol.Location{URI: "file://" + filepath.Join(dirA, "a.go")}},
	}}
	cliB := &symbolClient{symbols: []protocol.SymbolInformation{
		{Name: "Handler", Location: protocol.Location{URI: "file://" + filepath.Join(dirB, "b.go")}},
	}}

	factory := func(ctx context.Context, root string) (client.LSPClient, error) {
		switch root {
		case dirA:
			return cliA, nil
		case dirB:
			return cliB, nil
		}
		return nil, nil
	}
	reg := newTestRegistry(t, []string{dirA, dirB}, factory)

	syms, truncated, err := SearchAllModules(context.Background(), reg, "Handler", SymbolSearchOpts{TopK: 50, ExcludeTests: true})
	if err != nil {
		t.Fatalf("SearchAllModules: %v", err)
	}
	if truncated {
		t.Fatal("expected no truncation")
	}
	if len(syms) != 2 {
		t.Fatalf("expected 2 symbols, got %d", len(syms))
	}
	roots := map[string]bool{}
	for _, s := range syms {
		roots[s.ModuleRoot] = true
	}
	if !roots[dirA] || !roots[dirB] {
		t.Fatalf("expected symbols from both modules, got %v", roots)
	}
}

func TestSearchAllModules_FiltersPkgModVendorAndTests(t *testing.T) {
	dir := t.TempDir()
	writeGoMod(t, dir, "example.com/modA")

	cli := &symbolClient{symbols: []protocol.SymbolInformation{
		{Name: "Keep", Location: protocol.Location{URI: "file://" + filepath.Join(dir, "a.go")}},
		{Name: "Cached", Location: protocol.Location{URI: "file:///pkg/mod/foo@v1.0.0/foo.go"}},
		{Name: "Vendored", Location: protocol.Location{URI: "file://" + filepath.Join(dir, "vendor/v/v.go")}},
		{Name: "TestOnly", Location: protocol.Location{URI: "file://" + filepath.Join(dir, "a_test.go")}},
	}}
	factory := func(ctx context.Context, root string) (client.LSPClient, error) { return cli, nil }
	reg := newTestRegistry(t, []string{dir}, factory)

	syms, _, err := SearchAllModules(context.Background(), reg, "", SymbolSearchOpts{TopK: 50, ExcludeTests: true})
	if err != nil {
		t.Fatalf("SearchAllModules: %v", err)
	}
	if len(syms) != 1 || syms[0].Name != "Keep" {
		t.Fatalf("expected only Keep, got %+v", syms)
	}
}

func TestSearchAllModules_TruncatesAtTopK(t *testing.T) {
	dir := t.TempDir()
	writeGoMod(t, dir, "example.com/modA")

	var symbols []protocol.SymbolInformation
	for i := 0; i < 60; i++ {
		symbols = append(symbols, protocol.SymbolInformation{
			Name:     "Sym",
			Location: protocol.Location{URI: "file://" + filepath.Join(dir, "a.go")},
		})
	}
	cli := &symbolClient{symbols: symbols}
	factory := func(ctx context.Context, root string) (client.LSPClient, error) { return cli, nil }
	reg := newTestRegistry(t, []string{dir}, factory)

	syms, truncated, err := SearchAllModules(context.Background(), reg, "Sym", SymbolSearchOpts{TopK: 10, ExcludeTests: true})
	if err != nil {
		t.Fatalf("SearchAllModules: %v", err)
	}
	if !truncated {
		t.Fatal("expected truncation")
	}
	if len(syms) != 10 {
		t.Fatalf("expected 10 symbols, got %d", len(syms))
	}
}

func TestSearchAllModules_SkipsFailingModule(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	writeGoMod(t, dirA, "example.com/modA")
	writeGoMod(t, dirB, "example.com/modB")

	cliA := &symbolClient{symbols: []protocol.SymbolInformation{
		{Name: "Good", Location: protocol.Location{URI: "file://" + filepath.Join(dirA, "a.go")}},
	}}
	factory := func(ctx context.Context, root string) (client.LSPClient, error) {
		if root == dirB {
			return nil, errors.New("boom: gopls refused to start")
		}
		return cliA, nil
	}
	reg := newTestRegistry(t, []string{dirA, dirB}, factory)

	syms, _, err := SearchAllModules(context.Background(), reg, "Good", SymbolSearchOpts{TopK: 50, ExcludeTests: true})
	if err != nil {
		t.Fatalf("SearchAllModules: %v", err)
	}
	if len(syms) != 1 || syms[0].Name != "Good" {
		t.Fatalf("expected only Good from modA, got %+v", syms)
	}
}

func TestSortSymbols_ExactBeforePrefixBeforeSubstring(t *testing.T) {
	syms := []EnrichedSymbol{
		{SymbolInformation: protocol.SymbolInformation{Name: "ContainingHandler"}},
		{SymbolInformation: protocol.SymbolInformation{Name: "Handler"}},
		{SymbolInformation: protocol.SymbolInformation{Name: "HandlerHelper"}},
	}
	sortSymbols(syms, "Handler")
	if syms[0].Name != "Handler" {
		t.Fatalf("expected exact first, got %q", syms[0].Name)
	}
	if syms[1].Name != "HandlerHelper" {
		t.Fatalf("expected prefix next, got %q", syms[1].Name)
	}
}
