package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"

	mcpsrv "github.com/mark3labs/mcp-go/server"

	"github.com/ForeverSRC/mcp-go-coding/pkg/federation"
	"github.com/ForeverSRC/mcp-go-coding/pkg/fs"
	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/client"
	"github.com/ForeverSRC/mcp-go-coding/pkg/search"
	"github.com/ForeverSRC/mcp-go-coding/pkg/search/memory"
	"github.com/ForeverSRC/mcp-go-coding/pkg/tools"
)

var (
	newLSPClient = func(opts ...client.Option) (client.LSPClient, error) {
		return client.NewGoplsClient(opts...)
	}

	newLSPTools = func(lsp client.LSPClient, workspace string) toolRegistrar {
		return tools.NewLSPTools(lsp, workspace)
	}

	newSearcher = func(workspace string) (search.Searcher, error) {
		return memory.Build(context.Background(), workspace)
	}

	newStdioServer = func(s *mcpsrv.MCPServer) stdioServer {
		return &stdioServerAdapter{inner: mcpsrv.NewStdioServer(s)}
	}
)

type toolRegistrar interface {
	SetClientGetter(func() client.LSPClient)
	SetClientResolver(func(string) (client.LSPClient, error))
	SetModuleResolver(func(string) (string, error))
	SetResetFunc(func(error) bool)
	SetSearcher(search.Searcher)
	SetSymbolSearcher(tools.SymbolSearcher)
	Register(*mcpsrv.MCPServer)
}

type stdioServer interface {
	Listen(context.Context, io.Reader, io.Writer) error
}

type stdioServerAdapter struct {
	inner *mcpsrv.StdioServer
}

func (a *stdioServerAdapter) Listen(ctx context.Context, in io.Reader, out io.Writer) error {
	return a.inner.Listen(ctx, in, out)
}

type Service struct {
	config Config

	server  *mcpsrv.MCPServer
	logger  *slog.Logger
	logFile *os.File

	// Single-module compatibility mode (legacy): one shared gopls bound to the
	// workspace root via findGoRoot/resolveWorkspace. Nil in federation mode.
	lspClient   client.LSPClient
	clientMutex sync.RWMutex

	// Federation mode: one lazily-started gopls per discovered module. Nil in
	// single-module mode.
	registry *federation.Registry

	searcher search.Searcher

	fsWatcher fs.Runner
}

// shouldFederate reports whether the service runs in multi-module federation
// mode. Federation is active when the user opts in via Modules, CodeWorkspace,
// or the FederationMode flag; otherwise the legacy single-client path runs.
func (s *Service) shouldFederate() bool {
	return s.config.FederationMode || len(s.config.Modules) > 0 || s.config.CodeWorkspace != ""
}

// federationClientFactory builds the ClientFactory used by the registry: each
// module gets an isolated gopls started with GOWORK=off and the module root as
// workspace, so a meta-root go.work can never pull modules into a shared graph.
func (s *Service) federationClientFactory() federation.ClientFactory {
	return func(ctx context.Context, root string) (client.LSPClient, error) {
		opts := []client.Option{
			client.WithWorkspaceDir(root),
			client.WithGOWORK("off"),
			client.WithLogger(s.logger.With("component", "gopls", "module", root)),
			client.WithCallTimeout(s.config.RPCTimeout),
		}
		if s.config.GoplsPath != "" {
			opts = append(opts, client.WithExecutable(s.config.GoplsPath))
		}

		lspClient, err := newLSPClient(opts...)
		if err != nil {
			return nil, fmt.Errorf("create lsp client for module %q: %w", root, err)
		}

		initCtx, cancel := context.WithTimeout(ctx, s.config.ShutdownTimeout)
		defer cancel()
		if err := lspClient.Initialize(initCtx); err != nil {
			_ = lspClient.Close(context.Background())
			return nil, fmt.Errorf("initialize lsp client for module %q: %w", root, err)
		}
		return lspClient, nil
	}
}

// initRegistry discovers modules and builds the federation registry without
// starting any gopls (lazy start happens on first ClientForURI access).
func (s *Service) initRegistry(ctx context.Context) error {
	opts := federation.DiscoverOptions{
		AnchorDir:       s.config.WorkspaceDir,
		ExplicitModules: s.config.Modules,
		CodeWorkspace:   s.config.CodeWorkspace,
	}
	roots, err := federation.DiscoverModules(opts)
	if err != nil {
		return fmt.Errorf("discover modules: %w", err)
	}

	reg, err := federation.NewRegistry(roots, s.federationClientFactory())
	if err != nil {
		return fmt.Errorf("build module registry: %w", err)
	}

	s.registry = reg
	s.logger.Info("federation registry initialized", "modules", len(roots))
	return nil
}

// buildFederatedSearcher constructs a MultiSearcher with one in-memory index
// per discovered module root, so code_search fans out across all federated
// repositories. A per-module index build failure is logged and that module is
// dropped from the set rather than aborting startup.
func (s *Service) buildFederatedSearcher(ctx context.Context) (search.Searcher, error) {
	backends := make([]search.RootedSearcher, 0, len(s.registry.AllClients()))
	for _, m := range s.registry.AllClients() {
		be, err := newSearcher(m.Root)
		if err != nil {
			s.logger.Warn("skipping search index for module", "module", m.Root, "error", err)
			continue
		}
		backends = append(backends, search.RootedSearcher{Root: m.Root, Searcher: be})
	}
	if len(backends) == 0 {
		return nil, fmt.Errorf("no searchable modules built")
	}
	return search.NewMultiSearcher(backends), nil
}

func (s *Service) initLSPClient(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	s.clientMutex.Lock()
	defer s.clientMutex.Unlock()

	if s.lspClient != nil {
		_ = s.lspClient.Close(context.Background())
		s.lspClient = nil
	}

	opts := []client.Option{
		client.WithWorkspaceDir(s.config.WorkspaceDir),
		client.WithLogger(s.logger.With("component", "gopls")),
		client.WithCallTimeout(s.config.RPCTimeout),
	}
	if s.config.GoplsPath != "" {
		opts = append(opts, client.WithExecutable(s.config.GoplsPath))
	}

	lspClient, err := newLSPClient(opts...)
	if err != nil {
		return fmt.Errorf("create lsp client: %w", err)
	}

	initCtx, cancel := context.WithTimeout(ctx, s.config.ShutdownTimeout)
	defer cancel()

	if err := lspClient.Initialize(initCtx); err != nil {
		_ = lspClient.Close(context.Background())
		return fmt.Errorf("initialize lsp client: %w", err)
	}

	s.logger.Info("lsp client initialized")
	s.lspClient = lspClient
	return nil
}

func (s *Service) resetLSPClientIfNeeded(err error) bool {
	if err == nil {
		return false
	}

	if strings.Contains(err.Error(), "client closed") || strings.Contains(err.Error(), "not initialized") {
		s.logger.Warn("detected closed LSP client, reinitializing", "error", err)
		if initErr := s.initLSPClient(context.Background()); initErr != nil {
			s.logger.Error("failed to reinitialize LSP client", "error", initErr)
			return false
		}
		return true
	}

	return false
}

func (s *Service) GetLSPClient() client.LSPClient {
	s.clientMutex.RLock()
	defer s.clientMutex.RUnlock()
	return s.lspClient
}

func (s *Service) RegisterTools() {
	lspTools := newLSPTools(s.GetLSPClient(), s.config.WorkspaceDir)
	lspTools.SetSearcher(s.searcher)

	if s.registry != nil {
		// Federation mode: route each file URI to its module's gopls. Per-module
		// reset is not yet wired, so leave the default no-op resetFunc.
		reg := s.registry
		lspTools.SetClientResolver(func(uri string) (client.LSPClient, error) {
			c, _, err := reg.ClientForURI(context.Background(), uri)
			return c, err
		})
		lspTools.SetModuleResolver(func(uri string) (string, error) {
			_, m, err := reg.ClientForURI(context.Background(), uri)
			if err != nil {
				return "", err
			}
			if m == nil {
				return "", fmt.Errorf("no module for uri %q", uri)
			}
			return m.Root, nil
		})
		lspTools.SetSymbolSearcher(func(ctx context.Context, query string, opts federation.SymbolSearchOpts) ([]federation.EnrichedSymbol, bool, error) {
			return federation.SearchAllModules(ctx, reg, query, opts)
		})
	} else {
		// Single-module compatibility mode.
		lspTools.SetClientGetter(func() client.LSPClient {
			return s.GetLSPClient()
		})
		lspTools.SetResetFunc(func(err error) bool {
			return s.resetLSPClientIfNeeded(err)
		})
	}

	lspTools.Register(s.server)
}

func (s *Service) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	s.RegisterTools()

	srv := newStdioServer(s.server)

	s.logger.Info("serving MCP over stdio")

	if s.fsWatcher != nil {
		go s.fsWatcher.Run(ctx)
	}

	if err := srv.Listen(ctx, os.Stdin, os.Stdout); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func (s *Service) Close(ctx context.Context) {
	s.cleanup(ctx)
}

func (s *Service) cleanup(ctx context.Context) {
	s.clientMutex.Lock()
	client := s.lspClient
	s.lspClient = nil
	s.clientMutex.Unlock()

	if client != nil {
		_ = client.Close(ctx)
	}

	if s.registry != nil {
		_ = s.registry.Close(ctx)
		s.registry = nil
	}

	if s.logFile != nil {
		_ = s.logFile.Close()
		s.logFile = nil
	}
}

func setupLogger(cfg Config) (*os.File, *slog.Logger, error) {
	var writer io.Writer = os.Stdout
	var file *os.File
	if cfg.LogFile != "" {
		logFile, err := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, nil, fmt.Errorf("open log file: %w", err)
		}
		writer = logFile
		file = logFile
	}

	handlerOpts := &slog.HandlerOptions{Level: cfg.LogLevel}
	var handler slog.Handler
	if cfg.LogJSON {
		handler = slog.NewJSONHandler(writer, handlerOpts)
	} else {
		handler = slog.NewTextHandler(writer, handlerOpts)
	}

	return file, slog.New(handler), nil
}

func setupServer(logger *slog.Logger) *mcpsrv.MCPServer {
	srv := mcpsrv.NewMCPServer(
		"MCP LSP Go",
		"2.0.0",
		mcpsrv.WithLogging(),
		mcpsrv.WithToolCapabilities(true),
		mcpsrv.WithResourceCapabilities(true, true),
		mcpsrv.WithPromptCapabilities(true),
	)

	if logger != nil {
		logger.Info("MCP server initialized")
	}

	return srv
}
