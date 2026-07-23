package tools

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/ForeverSRC/mcp-go-coding/pkg/federation"
	"github.com/ForeverSRC/mcp-go-coding/pkg/search"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

var lookupGovulncheckBinary = exec.LookPath

func (t *LSPTools) registerWorkspaceTools(s *server.MCPServer) {
	t.registerCodeSearch(s)
	t.registerWorkspaceSymbols(s)
	t.registerGoModTidy(s)
	t.registerGovulncheck(s)
	t.registerModuleGraph(s)
}

func (t *LSPTools) registerCodeSearch(s *server.MCPServer) {
	tool := mcp.NewTool("code_search",
		mcp.WithDescription("Find code by natural language or identifier query. Returns file, symbol, line range, score, and summary."),
		mcp.WithTitleAnnotation("Code Search"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithString("query",
			mcp.Required(),
			mcp.Description("Natural language or identifier query"),
		),
		mcp.WithNumber("top_k",
			mcp.Description("Maximum number of results to return"),
		),
		mcp.WithBoolean("include_tests",
			mcp.Description("Whether to include test files in results"),
		),
	)

	s.AddTool(tool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, err := getArguments(request)
		if err != nil {
			return nil, err
		}

		query, err := getStringArg(args, "query")
		if err != nil {
			return nil, err
		}
		topK, err := getOptionalIntArg(args, "top_k", 10)
		if err != nil {
			return nil, err
		}
		includeTests, err := getOptionalBoolArg(args, "include_tests", false)
		if err != nil {
			return nil, err
		}
		if t.searcher == nil {
			return nil, fmt.Errorf("code search index not initialized")
		}

		results, err := t.searcher.Search(ctx, query, search.Options{
			TopK:         topK,
			IncludeTests: includeTests,
		})
		if err != nil {
			return nil, fmt.Errorf("code search failed: %w", err)
		}

		result, err := mcp.NewToolResultJSON(map[string]any{
			"query":         query,
			"top_k":         topK,
			"include_tests": includeTests,
			"results":       results,
		})
		if err != nil {
			return nil, err
		}
		return result, nil
	})
}

func (t *LSPTools) registerWorkspaceSymbols(s *server.MCPServer) {
	tool := mcp.NewTool("search_workspace_symbols",
		mcp.WithDescription("Search workspace symbols via LSP. In multi-module mode, fans out across all discovered modules, merges results, filters out /pkg/mod/, /vendor/, and _test.go, and returns the top 50 (truncated=true when capped)."),
		mcp.WithTitleAnnotation("Search Workspace Symbols"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithString("query",
			mcp.Required(),
			mcp.Description("Search query"),
		),
	)

	s.AddTool(tool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, err := getArguments(request)
		if err != nil {
			return nil, err
		}

		query, err := getStringArg(args, "query")
		if err != nil {
			return nil, err
		}

		if t.symbolSearcher != nil {
			symbols, truncated, err := t.symbolSearcher(ctx, query, federation.SymbolSearchOpts{
				TopK:         50,
				ExcludeTests: true,
			})
			if err != nil {
				return nil, t.handleLSPError(err)
			}
			result, err := mcp.NewToolResultJSON(map[string]any{
				"query":     query,
				"symbols":   symbols,
				"truncated": truncated,
			})
			if err != nil {
				return nil, err
			}
			return result, nil
		}

		// Single-module fallback.
		lspClient, err := t.clientForURI("")
		if err != nil {
			return nil, fmt.Errorf("LSP client not available: %w", err)
		}

		symbols, err := lspClient.WorkspaceSymbols(ctx, query)
		if err != nil {
			return nil, t.handleLSPError(err)
		}

		result, err := mcp.NewToolResultJSON(map[string]any{
			"query":     query,
			"symbols":   symbols,
			"truncated": false,
		})
		if err != nil {
			return nil, err
		}
		return result, nil
	})
}

func (t *LSPTools) registerGoModTidy(s *server.MCPServer) {
	tool := mcp.NewTool("run_go_mod_tidy",
		mcp.WithDescription("Execute go mod tidy in the workspace"),
		mcp.WithTitleAnnotation("Run Go Mod Tidy"),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithString("module_root",
			mcp.Description("Optional absolute path of the Go module to tidy. In multi-module setups, pass this so the command runs in the correct module instead of the workspace anchor."),
		),
	)

	s.AddTool(tool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, err := getArguments(request)
		if err != nil {
			return nil, err
		}
		dir, _ := getStringArg(args, "module_root")
		if dir == "" {
			dir = t.workspaceDir
		}

		token := getProgressToken(request.Params.Meta)
		sendProgressNotification(ctx, s, token, "Running go mod tidy")
		result, err := t.runCommandIn(ctx, s, token, dir, "go", "mod", "tidy")
		if err != nil {
			return t.commandFailureResult("go mod tidy", result, err)
		}

		payload := map[string]any{"result": result, "module_root": dir}
		toolResult, err := mcp.NewToolResultJSON(payload)
		if err != nil {
			return nil, err
		}
		return toolResult, nil
	})
}

func (t *LSPTools) registerGovulncheck(s *server.MCPServer) {
	tool := mcp.NewTool("run_govulncheck",
		mcp.WithDescription("Execute govulncheck ./... in the workspace"),
		mcp.WithTitleAnnotation("Run Govulncheck"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithString("module_root",
			mcp.Description("Optional absolute path of the Go module to scan. In multi-module setups, pass this so govulncheck runs in the correct module."),
		),
	)

	s.AddTool(tool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, err := getArguments(request)
		if err != nil {
			return nil, err
		}
		dir, _ := getStringArg(args, "module_root")
		if dir == "" {
			dir = t.workspaceDir
		}

		token := getProgressToken(request.Params.Meta)
		cmd, cmdArgs, fallback := determineGovulncheckCommand()
		if fallback {
			sendProgressNotification(ctx, s, token, "Running govulncheck via go run (binary not found in PATH)")
		} else {
			sendProgressNotification(ctx, s, token, "Running govulncheck ./...")
		}

		result, err := t.runCommandIn(ctx, s, token, dir, cmd, cmdArgs...)
		if err != nil {
			var execErr *exec.Error
			if errors.As(err, &execErr) {
				return mcp.NewToolResultError(fmt.Sprintf("%s binary not found", execErr.Name)), nil
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return mcp.NewToolResultError("govulncheck timed out"), nil
			}
			return t.commandFailureResult(strings.Join(result.Command, " "), result, err)
		}

		payload := map[string]any{"result": result, "module_root": dir}
		toolResult, err := mcp.NewToolResultJSON(payload)
		if err != nil {
			return nil, err
		}
		return toolResult, nil
	})
}

func determineGovulncheckCommand() (string, []string, bool) {
	if path, err := lookupGovulncheckBinary("govulncheck"); err == nil {
		return path, []string{"./..."}, false
	}
	return "go", []string{"run", "golang.org/x/vuln/cmd/govulncheck@latest", "./..."}, true
}

func (t *LSPTools) registerModuleGraph(s *server.MCPServer) {
	tool := mcp.NewTool("module_graph",
		mcp.WithDescription("Return the Go module dependency graph"),
		mcp.WithTitleAnnotation("Module Graph"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithString("module_root",
			mcp.Description("Optional absolute path of the Go module whose graph to return. In multi-module setups, pass this so the graph reflects the correct module."),
		),
	)

	s.AddTool(tool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, err := getArguments(request)
		if err != nil {
			return nil, err
		}
		dir, _ := getStringArg(args, "module_root")
		if dir == "" {
			dir = t.workspaceDir
		}

		token := getProgressToken(request.Params.Meta)
		sendProgressNotification(ctx, s, token, "Building module graph")
		// Disable per-line progress streaming here to avoid overwhelming clients
		// with thousands of dependency lines (they remain in the tool result).
		result, err := t.runCommandIn(ctx, s, nil, dir, "go", "mod", "graph")
		if err != nil {
			return t.commandFailureResult("go mod graph", result, err)
		}

		payload := map[string]any{
			"result":      result,
			"module_root": dir,
		}
		toolResult, err := mcp.NewToolResultJSON(payload)
		if err != nil {
			return nil, err
		}
		return toolResult, nil
	})
}
