package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"

	"github.com/ForeverSRC/mcp-go-coding/pkg/federation"
	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/client"
	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/protocol"
)

// uriFakeClient is a fakeLSPClient that returns module-specific data and
// records the URI of the last LSP call, so routing can be asserted.
type uriFakeClient struct {
	root        string
	diagnostics []protocol.Diagnostic
	symbols     []protocol.SymbolInformation
	lastURI     string
}

func (f *uriFakeClient) Initialize(context.Context) error { return nil }
func (f *uriFakeClient) Shutdown(context.Context) error   { return nil }
func (f *uriFakeClient) Close(context.Context) error      { return nil }
func (f *uriFakeClient) GoToDefinition(ctx context.Context, uri string, l, c int) ([]protocol.Location, error) {
	f.lastURI = uri
	return []protocol.Location{{URI: uri + "#def"}}, nil
}
func (f *uriFakeClient) FindReferences(context.Context, string, int, int, bool) ([]protocol.Location, error) {
	return nil, nil
}
func (f *uriFakeClient) GetDiagnostics(ctx context.Context, uri string) ([]protocol.Diagnostic, error) {
	f.lastURI = uri
	return f.diagnostics, nil
}
func (f *uriFakeClient) DidOpen(context.Context, string, string, string) error { return nil }
func (f *uriFakeClient) DidClose(context.Context, string) error                { return nil }
func (f *uriFakeClient) GetHover(context.Context, string, int, int) (string, error) {
	return "", nil
}
func (f *uriFakeClient) GetCompletion(context.Context, string, int, int) ([]string, error) {
	return nil, nil
}
func (f *uriFakeClient) DocumentFormatting(context.Context, string) ([]protocol.TextEdit, error) {
	return nil, nil
}
func (f *uriFakeClient) Rename(context.Context, string, int, int, string) (*protocol.WorkspaceEdit, error) {
	return nil, nil
}
func (f *uriFakeClient) CodeActions(context.Context, string, protocol.Range) ([]protocol.CodeAction, error) {
	return nil, nil
}
func (f *uriFakeClient) WorkspaceSymbols(context.Context, string) ([]protocol.SymbolInformation, error) {
	return f.symbols, nil
}
func (f *uriFakeClient) DocumentSymbols(context.Context, string) ([]protocol.DocumentSymbol, error) {
	return nil, nil
}
func (f *uriFakeClient) OnDiagnostics(client.DiagnosticsHandler) func() { return func() {} }
func (f *uriFakeClient) NotifyDidChangeWatchedFiles(context.Context, []protocol.FileEvent) error {
	return nil
}

func writeModule(t *testing.T, dir, modulePath string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+modulePath+"\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestFederationEndToEnd_RoutingAndSymbolMerge builds a real federation
// registry over two modules (one healthy, one with a failing gopls factory),
// wires it into LSPTools, and asserts that file-level tools route to the
// owning module and that symbol search merges across modules while skipping
// the broken one.
func TestFederationEndToEnd_RoutingAndSymbolMerge(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	writeModule(t, dirA, "example.com/modA")
	writeModule(t, dirB, "example.com/modB")

	cliA := &uriFakeClient{
		root:        dirA,
		diagnostics: []protocol.Diagnostic{{Message: "modA-diag"}},
		symbols: []protocol.SymbolInformation{
			{Name: "ModAFunc", Location: protocol.Location{URI: "file://" + filepath.Join(dirA, "a.go")}},
		},
	}
	// modB's gopls fails to start; modA must still work.
	factory := func(ctx context.Context, root string) (client.LSPClient, error) {
		switch root {
		case dirA:
			return cliA, nil
		case dirB:
			return nil, errModBBoom
		}
		return nil, nil
	}

	reg, err := federation.NewRegistry([]string{dirA, dirB}, factory)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close(context.Background()) })

	tools := NewLSPTools(nil, dirA)
	tools.SetClientResolver(func(uri string) (client.LSPClient, error) {
		c, _, err := reg.ClientForURI(context.Background(), uri)
		return c, err
	})
	tools.SetModuleResolver(func(uri string) (string, error) {
		_, m, err := reg.ClientForURI(context.Background(), uri)
		if err != nil || m == nil {
			return "", err
		}
		return m.Root, nil
	})
	tools.SetSymbolSearcher(func(ctx context.Context, query string, opts federation.SymbolSearchOpts) ([]federation.EnrichedSymbol, bool, error) {
		return federation.SearchAllModules(ctx, reg, query, opts)
	})

	srv := mcpsrv.NewMCPServer("test", "1.0")
	tools.Register(srv)

	// check_diagnostics on a modA file routes to cliA and returns modA diagnostics.
	diagTool := srv.GetTool("check_diagnostics")
	fileA := "file://" + filepath.Join(dirA, "a.go")
	res, err := diagTool.Handler(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: "check_diagnostics", Arguments: map[string]any{"file_uri": fileA}},
	})
	if err != nil {
		t.Fatalf("check_diagnostics: %v", err)
	}
	payload := structured(res)
	diags, _ := payload["diagnostics"].([]any)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic from modA, got %v", diags)
	}
	if cliA.lastURI != fileA {
		t.Fatalf("expected modA client to handle %s, got %s", fileA, cliA.lastURI)
	}

	// A file under modB cannot be served (its gopls failed to start).
	fileB := "file://" + filepath.Join(dirB, "b.go")
	_, err = diagTool.Handler(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: "check_diagnostics", Arguments: map[string]any{"file_uri": fileB}},
	})
	if err == nil {
		t.Fatal("expected error for modB file whose gopls failed to start")
	}

	// search_workspace_symbols merges across modules and skips the broken one.
	symTool := srv.GetTool("search_workspace_symbols")
	res, err = symTool.Handler(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: "search_workspace_symbols", Arguments: map[string]any{"query": "ModA"}},
	})
	if err != nil {
		t.Fatalf("search_workspace_symbols: %v", err)
	}
	payload = structured(res)
	syms, _ := payload["symbols"].([]any)
	if len(syms) != 1 {
		t.Fatalf("expected 1 symbol from modA, got %v", syms)
	}
	if payload["truncated"] != false {
		t.Fatalf("expected truncated=false, got %v", payload["truncated"])
	}
}

// errModBBoom simulates a gopls startup failure for modB.
var errModBBoom = federationBoom("modB gopls failed to start")

type federationBoom string

func (b federationBoom) Error() string { return string(b) }
