package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"

	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/client"
	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/protocol"
	"github.com/ForeverSRC/mcp-go-coding/pkg/search"
	"github.com/ForeverSRC/mcp-go-coding/pkg/tools"
)

type stubLSPClient struct {
	initializeErr error
	closeErr      error
}

func (s *stubLSPClient) Initialize(ctx context.Context) error { return s.initializeErr }
func (s *stubLSPClient) Shutdown(ctx context.Context) error   { return nil }
func (s *stubLSPClient) Close(ctx context.Context) error      { return s.closeErr }
func (s *stubLSPClient) GoToDefinition(ctx context.Context, uri string, line, character int) ([]protocol.Location, error) {
	return nil, nil
}
func (s *stubLSPClient) FindReferences(ctx context.Context, uri string, line, character int, includeDeclaration bool) ([]protocol.Location, error) {
	return nil, nil
}
func (s *stubLSPClient) GetDiagnostics(ctx context.Context, uri string) ([]protocol.Diagnostic, error) {
	return nil, nil
}
func (s *stubLSPClient) DidOpen(ctx context.Context, uri, languageID, text string) error { return nil }
func (s *stubLSPClient) DidClose(ctx context.Context, uri string) error                  { return nil }
func (s *stubLSPClient) GetHover(ctx context.Context, uri string, line, character int) (string, error) {
	return "", nil
}
func (s *stubLSPClient) GetCompletion(ctx context.Context, uri string, line, character int) ([]string, error) {
	return nil, nil
}
func (s *stubLSPClient) DocumentFormatting(ctx context.Context, uri string) ([]protocol.TextEdit, error) {
	return nil, nil
}
func (s *stubLSPClient) Rename(ctx context.Context, uri string, line, character int, newName string) (*protocol.WorkspaceEdit, error) {
	return nil, nil
}
func (s *stubLSPClient) CodeActions(ctx context.Context, uri string, rng protocol.Range) ([]protocol.CodeAction, error) {
	return nil, nil
}
func (s *stubLSPClient) WorkspaceSymbols(ctx context.Context, query string) ([]protocol.SymbolInformation, error) {
	return nil, nil
}
func (s *stubLSPClient) DocumentSymbols(ctx context.Context, uri string) ([]protocol.DocumentSymbol, error) {
	return nil, nil
}
func (s *stubLSPClient) OnDiagnostics(handler client.DiagnosticsHandler) func() { return func() {} }
func (s *stubLSPClient) NotifyDidChangeWatchedFiles(ctx context.Context, changes []protocol.FileEvent) error {
	return nil
}

type recordingLSPNotifier struct {
	calls int
	err   error
}

func (n *recordingLSPNotifier) NotifyDidChangeWatchedFiles(context.Context, []protocol.FileEvent) error {
	n.calls++
	return n.err
}

type recordingChangeAwareSearcher struct {
	calls int
	err   error
}

func (s *recordingChangeAwareSearcher) Search(context.Context, string, search.Options) ([]search.Result, error) {
	return nil, nil
}

func (s *recordingChangeAwareSearcher) ApplyFileChanges(context.Context, []protocol.FileEvent) error {
	s.calls++
	return s.err
}

func TestResourceDefinitions(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module example.com/test"), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.Mkdir(filepath.Join(tmp, "pkg"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	svc := &Service{config: Config{WorkspaceDir: tmp}}
	defs := svc.resourceDefinitions()
	if len(defs) != 2 {
		t.Fatalf("expected 2 resources, got %d", len(defs))
	}

	var overview resourceDefinition
	var goMod resourceDefinition
	for _, def := range defs {
		switch def.resource.URI {
		case "resource://workspace/overview":
			overview = def
		case "resource://workspace/go.mod":
			goMod = def
		}
	}

	if overview.resource.URI == "" || goMod.resource.URI == "" {
		t.Fatal("missing expected resource definitions")
	}

	ctx := context.Background()
	contents, err := overview.handler(ctx, mcp.ReadResourceRequest{Params: mcp.ReadResourceParams{URI: overview.resource.URI}})
	if err != nil {
		t.Fatalf("overview handler error: %v", err)
	}
	if len(contents) != 1 {
		t.Fatalf("expected one overview content, got %d", len(contents))
	}
	text := contents[0].(mcp.TextResourceContents).Text
	var summary struct {
		Root string `json:"root"`
	}
	if unmarshalErr := json.Unmarshal([]byte(text), &summary); unmarshalErr != nil {
		t.Fatalf("unmarshal overview: %v", unmarshalErr)
	}
	if !strings.HasSuffix(summary.Root, filepath.Base(tmp)) {
		t.Fatalf("expected root suffix %s, got %s", filepath.Base(tmp), summary.Root)
	}

	modContents, err := goMod.handler(ctx, mcp.ReadResourceRequest{Params: mcp.ReadResourceParams{URI: goMod.resource.URI}})
	if err != nil {
		t.Fatalf("gomod handler error: %v", err)
	}
	gotGoMod := modContents[0].(mcp.TextResourceContents).Text
	if !strings.Contains(gotGoMod, "module example.com/test") {
		t.Fatalf("unexpected go.mod contents %q", gotGoMod)
	}
}

func TestPromptDefinitions(t *testing.T) {
	svc := &Service{config: Config{WorkspaceDir: "/workspace"}}
	defs := svc.promptDefinitions()
	if len(defs) != 2 {
		t.Fatalf("expected two prompt definitions, got %d", len(defs))
	}

	var diag promptDefinition
	var refactor promptDefinition
	for _, def := range defs {
		switch def.prompt.Name {
		case "summarize_diagnostics":
			diag = def
		case "refactor_plan":
			refactor = def
		}
	}
	if diag.prompt.Name == "" || refactor.prompt.Name == "" {
		t.Fatal("missing prompt definitions")
	}

	res, err := diag.handler(context.Background(), mcp.GetPromptRequest{})
	if err != nil {
		t.Fatalf("diag handler error: %v", err)
	}
	if len(res.Messages) != 1 || !strings.Contains(res.Messages[0].Content.(mcp.TextContent).Text, "diagnostics") {
		t.Fatalf("unexpected diagnostics prompt message: %#v", res.Messages)
	}

	refReq := mcp.GetPromptRequest{
		Params: mcp.GetPromptParams{
			Arguments: map[string]string{"diagnostics": `{"issues":1}`},
		},
	}
	refRes, err := refactor.handler(context.Background(), refReq)
	if err != nil {
		t.Fatalf("refactor handler error: %v", err)
	}
	text := refRes.Messages[0].Content.(mcp.TextContent).Text
	if !strings.Contains(text, "/workspace") || !strings.Contains(text, "diagnostics") {
		t.Fatalf("unexpected refactor prompt text %q", text)
	}
}

func TestRegisterToolsUsesFactory(t *testing.T) {
	origFactory := newLSPTools
	t.Cleanup(func() { newLSPTools = origFactory })

	fake := &fakeToolset{}
	newLSPTools = func(client.LSPClient, string) toolRegistrar {
		return fake
	}

	svc := &Service{
		config:    Config{WorkspaceDir: "."},
		server:    mcpsrv.NewMCPServer("test", "1.0"),
		lspClient: &stubLSPClient{},
	}
	svc.RegisterTools()

	if !fake.setClientGetter {
		t.Fatal("expected client getter to be set")
	}
	if !fake.setResetFunc {
		t.Fatal("expected reset func to be set")
	}
	if !fake.setSearcher {
		t.Fatal("expected searcher to be set")
	}
	if fake.registeredWith != svc.server {
		t.Fatal("tools not registered with server")
	}
}

func TestResetLSPClientIfNeeded(t *testing.T) {
	origFactory := newLSPClient
	t.Cleanup(func() { newLSPClient = origFactory })

	var initCount int
	newLSPClient = func(opts ...client.Option) (client.LSPClient, error) {
		initCount++
		return &stubLSPClient{}, nil
	}

	svc := &Service{
		config: Config{WorkspaceDir: "."},
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	if !svc.resetLSPClientIfNeeded(errors.New("client closed: io.EOF")) {
		t.Fatal("expected reset to trigger")
	}
	if initCount != 1 {
		t.Fatalf("expected init once, got %d", initCount)
	}
	if svc.resetLSPClientIfNeeded(nil) {
		t.Fatal("should not reset on nil errors")
	}
}

func TestServiceStartInvokesStdioServer(t *testing.T) {
	origFactory := newLSPTools
	origStdio := newStdioServer
	t.Cleanup(func() {
		newLSPTools = origFactory
		newStdioServer = origStdio
	})

	fakeTools := &fakeToolset{}
	newLSPTools = func(client.LSPClient, string) toolRegistrar {
		return fakeTools
	}

	fakeStdio := &fakeStdioServer{}
	newStdioServer = func(*mcpsrv.MCPServer) stdioServer {
		return fakeStdio
	}

	svc := &Service{
		config:    Config{WorkspaceDir: "."},
		server:    mcpsrv.NewMCPServer("test", "1.0"),
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		lspClient: &stubLSPClient{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := svc.Start(ctx); err != nil {
		t.Fatalf("start returned error: %v", err)
	}

	if !fakeTools.registerCalled {
		t.Fatal("expected tools to register during Start")
	}
	if !fakeStdio.listenCalled {
		t.Fatal("expected stdio server Listen to be invoked")
	}
}

func TestNewServiceReturnsSearcherError(t *testing.T) {
	origSearcher := newSearcher
	t.Cleanup(func() { newSearcher = origSearcher })

	newSearcher = func(string) (search.Searcher, error) {
		return nil, errors.New("index build failed")
	}

	_, err := NewService(Config{WorkspaceDir: t.TempDir()})
	if err == nil || err.Error() != "build code search index: index build failed" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestNewServiceFederationModeBuildsRegistry(t *testing.T) {
	modDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module modA\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.WorkspaceDir = modDir
	cfg.Modules = []string{modDir}

	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService federation: %v", err)
	}
	t.Cleanup(func() { svc.Close(context.Background()) })

	if svc.registry == nil {
		t.Fatal("federation mode must build a registry")
	}
	if svc.lspClient != nil {
		t.Fatal("federation mode must not create a single lsp client")
	}
	overview := svc.registry.Overview()
	if len(overview) != 1 || overview[0].Name != "modA" {
		t.Fatalf("expected one module modA, got %+v", overview)
	}
}

func TestNewServiceSingleModuleCompatNoFederation(t *testing.T) {
	origClient := newLSPClient
	t.Cleanup(func() { newLSPClient = origClient })
	newLSPClient = func(opts ...client.Option) (client.LSPClient, error) {
		return &stubLSPClient{}, nil
	}

	modDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module modA\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.WorkspaceDir = modDir
	// No Modules / CodeWorkspace / FederationMode → single-module compat.

	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService single-module: %v", err)
	}
	t.Cleanup(func() { svc.Close(context.Background()) })

	if svc.lspClient == nil {
		t.Fatal("single-module mode must build a shared lsp client")
	}
	if svc.registry != nil {
		t.Fatal("single-module mode must not build a registry")
	}
}

func TestRegisterToolsFederationWiresResolvers(t *testing.T) {
	origFactory := newLSPTools
	t.Cleanup(func() { newLSPTools = origFactory })

	fake := &fakeToolset{}
	newLSPTools = func(client.LSPClient, string) toolRegistrar {
		return fake
	}

	modDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module modA\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.WorkspaceDir = modDir
	cfg.Modules = []string{modDir}

	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { svc.Close(context.Background()) })
	svc.server = mcpsrv.NewMCPServer("test", "1.0")
	svc.RegisterTools()

	if !fake.setClientResolver {
		t.Fatal("federation mode must wire client resolver")
	}
	if !fake.setModuleResolver {
		t.Fatal("federation mode must wire module resolver")
	}
	if !fake.setSymbolSearcher {
		t.Fatal("federation mode must wire symbol searcher")
	}
	if fake.setClientGetter {
		t.Fatal("federation mode must not wire single-client getter")
	}
}

func TestCombinedFSNotifierNotifiesBothLSPAndSearcher(t *testing.T) {
	lspNotifier := &recordingLSPNotifier{}
	searcher := &recordingChangeAwareSearcher{}

	err := combinedFSNotifier{
		lsp:      lspNotifier,
		searcher: searcher,
	}.NotifyDidChangeWatchedFiles(context.Background(), []protocol.FileEvent{{
		URI:  "file:///workspace/foo.go",
		Type: protocol.FileChanged,
	}})
	if err != nil {
		t.Fatalf("notify changes: %v", err)
	}
	if lspNotifier.calls != 1 {
		t.Fatalf("expected lsp notifier to be called once, got %d", lspNotifier.calls)
	}
	if searcher.calls != 1 {
		t.Fatalf("expected searcher to be called once, got %d", searcher.calls)
	}
}

func TestCombinedFSNotifierStopsOnLSPError(t *testing.T) {
	lspNotifier := &recordingLSPNotifier{err: errors.New("lsp failed")}
	searcher := &recordingChangeAwareSearcher{}

	err := combinedFSNotifier{
		lsp:      lspNotifier,
		searcher: searcher,
	}.NotifyDidChangeWatchedFiles(context.Background(), []protocol.FileEvent{{
		URI:  "file:///workspace/foo.go",
		Type: protocol.FileChanged,
	}})
	if err == nil || err.Error() != "lsp failed" {
		t.Fatalf("unexpected error: %v", err)
	}
	if searcher.calls != 0 {
		t.Fatalf("expected searcher not to be called after lsp failure, got %d", searcher.calls)
	}
}

func TestConfigNormalize(t *testing.T) {
	tmp := t.TempDir()
	cfg := Config{
		WorkspaceDir: tmp,
	}
	if err := cfg.Normalize(); err != nil {
		t.Fatalf("normalize failed: %v", err)
	}
	if cfg.WorkspaceDir == tmp {
		if !filepath.IsAbs(cfg.WorkspaceDir) {
			t.Fatalf("expected absolute workspace, got %s", cfg.WorkspaceDir)
		}
	}
	if cfg.RPCTimeout != 45*time.Second || cfg.ShutdownTimeout != 15*time.Second {
		t.Fatalf("unexpected defaults %+v", cfg)
	}

	cfg.WorkspaceDir = filepath.Join(tmp, "missing")
	if err := cfg.Normalize(); err == nil {
		t.Fatal("expected error for invalid workspace")
	}
}

func TestConfigNormalizeModules(t *testing.T) {
	modDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module modA\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Valid absolute module path.
	cfg := Config{WorkspaceDir: t.TempDir(), Modules: []string{modDir}}
	if err := cfg.Normalize(); err != nil {
		t.Fatalf("normalize with valid module: %v", err)
	}

	// Relative module path rejected.
	cfg = Config{WorkspaceDir: t.TempDir(), Modules: []string{"relative/path"}}
	if err := cfg.Normalize(); err == nil {
		t.Fatal("expected error for relative module path")
	}

	// Module without go.mod rejected.
	empty := t.TempDir()
	cfg = Config{WorkspaceDir: t.TempDir(), Modules: []string{empty}}
	if err := cfg.Normalize(); err == nil {
		t.Fatal("expected error for module missing go.mod")
	}

	// Invalid code-workspace path rejected.
	cfg = Config{WorkspaceDir: t.TempDir(), CodeWorkspace: filepath.Join(t.TempDir(), "missing.code-workspace")}
	if err := cfg.Normalize(); err == nil {
		t.Fatal("expected error for missing code-workspace file")
	}
}

func TestFederationOverviewResource(t *testing.T) {
	modDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module modA\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.WorkspaceDir = modDir
	cfg.Modules = []string{modDir}

	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { svc.Close(context.Background()) })

	defs := svc.resourceDefinitions()
	var overview resourceDefinition
	for _, def := range defs {
		if def.resource.URI == "resource://workspace/overview" {
			overview = def
		}
	}
	if overview.resource.URI == "" {
		t.Fatal("missing overview resource")
	}

	contents, err := overview.handler(context.Background(), mcp.ReadResourceRequest{Params: mcp.ReadResourceParams{URI: overview.resource.URI}})
	if err != nil {
		t.Fatalf("overview handler: %v", err)
	}
	text := contents[0].(mcp.TextResourceContents).Text
	var parsed struct {
		Federation bool `json:"federation"`
		Modules    []struct {
			Module string `json:"module"`
			Ready  bool   `json:"ready"`
		} `json:"modules"`
	}
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !parsed.Federation {
		t.Fatal("expected federation=true")
	}
	if len(parsed.Modules) != 1 || parsed.Modules[0].Module != "modA" {
		t.Fatalf("expected one module modA, got %+v", parsed.Modules)
	}
	// Lazy start: Ready may be false until first access; listing is what matters.
}

func TestBuildWorkspaceSummary(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	if err := os.Mkdir(filepath.Join(tmp, "pkg"), 0o755); err != nil {
		t.Fatalf("mkdir pkg: %v", err)
	}

	summary, err := buildWorkspaceSummary(tmp)
	if err != nil {
		t.Fatalf("build summary error: %v", err)
	}
	if !strings.Contains(summary, `"GoFiles"`) && !strings.Contains(summary, "go_files") {
		t.Fatalf("summary missing go files: %s", summary)
	}
	if !strings.Contains(summary, "pkg") {
		t.Fatalf("summary missing directory: %s", summary)
	}
}

type fakeToolset struct {
	setClientGetter   bool
	setClientResolver bool
	setModuleResolver bool
	setResetFunc      bool
	setSearcher       bool
	setSymbolSearcher bool
	registerCalled    bool
	registeredWith    *mcpsrv.MCPServer
}

func (f *fakeToolset) SetClientGetter(func() client.LSPClient) {
	f.setClientGetter = true
}

func (f *fakeToolset) SetClientResolver(func(string) (client.LSPClient, error)) {
	f.setClientResolver = true
}

func (f *fakeToolset) SetModuleResolver(func(string) (string, error)) {
	f.setModuleResolver = true
}

func (f *fakeToolset) SetResetFunc(func(error) bool) {
	f.setResetFunc = true
}

func (f *fakeToolset) SetSearcher(search.Searcher) {
	f.setSearcher = true
}

func (f *fakeToolset) SetSymbolSearcher(tools.SymbolSearcher) {
	f.setSymbolSearcher = true
}

func (f *fakeToolset) Register(s *mcpsrv.MCPServer) {
	f.registerCalled = true
	f.registeredWith = s
}

type fakeStdioServer struct {
	listenCalled bool
}

func (f *fakeStdioServer) Listen(ctx context.Context, _ io.Reader, _ io.Writer) error {
	f.listenCalled = true
	return context.Canceled
}
