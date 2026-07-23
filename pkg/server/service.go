package server

import (
	"context"
	"fmt"

	"github.com/ForeverSRC/mcp-go-coding/pkg/federation"
	"github.com/ForeverSRC/mcp-go-coding/pkg/fs"
	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/protocol"
	"github.com/ForeverSRC/mcp-go-coding/pkg/search"
)

type lspFSNotifier interface {
	NotifyDidChangeWatchedFiles(context.Context, []protocol.FileEvent) error
}

type combinedFSNotifier struct {
	lsp      lspFSNotifier
	searcher search.ChangeAwareSearcher
}

// lazyModuleNotifier resolves its module's gopls client on demand via the
// registry, so fs watching can start before any gopls has been lazily launched.
type lazyModuleNotifier struct {
	reg  *federation.Registry
	root string
}

func (n *lazyModuleNotifier) NotifyDidChangeWatchedFiles(ctx context.Context, changes []protocol.FileEvent) error {
	cli, _, err := n.reg.ClientForRoot(ctx, n.root)
	if err != nil {
		return err
	}
	return cli.NotifyDidChangeWatchedFiles(ctx, changes)
}

func (n combinedFSNotifier) NotifyDidChangeWatchedFiles(ctx context.Context, changes []protocol.FileEvent) error {
	if n.lsp != nil {
		if err := n.lsp.NotifyDidChangeWatchedFiles(ctx, changes); err != nil {
			return err
		}
	}
	if n.searcher != nil {
		if err := n.searcher.ApplyFileChanges(ctx, changes); err != nil {
			return err
		}
	}
	return nil
}

// NewService creates a fully configured MCP service ready to serve requests.
func NewService(cfg Config) (*Service, error) {
	if err := cfg.Normalize(); err != nil {
		return nil, err
	}

	logFile, logger, err := setupLogger(cfg)
	if err != nil {
		return nil, err
	}

	svc := &Service{
		config:  cfg,
		logger:  logger,
		logFile: logFile,
	}

	searcher, err := newSearcher(cfg.WorkspaceDir)
	if err != nil {
		svc.cleanup(context.Background())
		return nil, fmt.Errorf("build code search index: %w", err)
	}
	svc.searcher = searcher

	if svc.shouldFederate() {
		if err := svc.initRegistry(context.Background()); err != nil {
			svc.cleanup(context.Background())
			return nil, fmt.Errorf("bootstrap federation registry: %w", err)
		}
		// Build one code-search index per module and fan queries out across
		// them, so code_search covers every federated repository.
		federated, err := svc.buildFederatedSearcher(context.Background())
		if err != nil {
			svc.cleanup(context.Background())
			return nil, fmt.Errorf("build federated search index: %w", err)
		}
		svc.searcher = federated
	} else {
		if err := svc.initLSPClient(context.Background()); err != nil {
			svc.cleanup(context.Background())
			return nil, fmt.Errorf("bootstrap lsp client: %w", err)
		}
	}

	svc.server = setupServer(logger)
	svc.registerResources()
	svc.registerPrompts()

	if cfg.FSWatch {
		var changeAware search.ChangeAwareSearcher
		if ca, ok := svc.searcher.(search.ChangeAwareSearcher); ok {
			changeAware = ca
		}
		if svc.shouldFederate() {
			// One watcher per module; each routes to its own lazily-started gopls,
			// while the shared MultiSearcher fans file changes to the right index.
			modules := svc.registry.AllClients()
			mods := make([]fs.ModuleWatch, 0, len(modules))
			for _, m := range modules {
				notifier := &lazyModuleNotifier{reg: svc.registry, root: m.Root}
				mods = append(mods, fs.ModuleWatch{
					Root:     m.Root,
					Notifier: combinedFSNotifier{lsp: notifier, searcher: changeAware},
				})
			}
			svc.fsWatcher = fs.NewMultiWatcher(mods).WithLogger(logger.With("component", "fs_watcher"))
		} else if notifier, ok := svc.lspClient.(lspFSNotifier); ok {
			watcher := fs.NewWatcher(cfg.WorkspaceDir, combinedFSNotifier{
				lsp:      notifier,
				searcher: changeAware,
			})
			svc.fsWatcher = watcher.WithLogger(logger.With("component", "fs_watcher"))
		}
	}

	return svc, nil
}
