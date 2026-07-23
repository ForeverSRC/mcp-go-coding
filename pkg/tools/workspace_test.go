package tools

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"
)

type dirCapturingRunner struct {
	dirs   []string
	result commandResult
}

func (d *dirCapturingRunner) Run(t *LSPTools, ctx context.Context, srv *mcpsrv.MCPServer, token mcp.ProgressToken, dir, name string, args ...string) (commandResult, error) {
	d.dirs = append(d.dirs, dir)
	return d.result, nil
}

func TestRunGoModTidy_UsesModuleRoot(t *testing.T) {
	runner := &dirCapturingRunner{result: commandResult{Command: []string{"go", "mod", "tidy"}}}
	tools := NewLSPTools(nil, "/workspace")
	tools.commandRunner = runner.Run

	srv := mcpsrv.NewMCPServer("test", "1.0")
	tools.registerGoModTidy(srv)
	tool := srv.GetTool("run_go_mod_tidy")

	modRoot := t.TempDir()
	_, err := tool.Handler(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: "run_go_mod_tidy", Arguments: map[string]any{"module_root": modRoot}},
	})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	if len(runner.dirs) != 1 || runner.dirs[0] != modRoot {
		t.Fatalf("expected cmd.Dir=%s, got %v", modRoot, runner.dirs)
	}
}

func TestRunGoModTidy_FallsBackToWorkspace(t *testing.T) {
	runner := &dirCapturingRunner{result: commandResult{Command: []string{"go", "mod", "tidy"}}}
	tools := NewLSPTools(nil, "/workspace")
	tools.commandRunner = runner.Run

	srv := mcpsrv.NewMCPServer("test", "1.0")
	tools.registerGoModTidy(srv)
	tool := srv.GetTool("run_go_mod_tidy")

	_, err := tool.Handler(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: "run_go_mod_tidy", Arguments: map[string]any{}},
	})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	if len(runner.dirs) != 1 || runner.dirs[0] != "/workspace" {
		t.Fatalf("expected cmd.Dir=/workspace, got %v", runner.dirs)
	}
}

func TestModuleGraph_UsesModuleRoot(t *testing.T) {
	runner := &dirCapturingRunner{result: commandResult{Command: []string{"go", "mod", "graph"}}}
	tools := NewLSPTools(nil, "/workspace")
	tools.commandRunner = runner.Run

	srv := mcpsrv.NewMCPServer("test", "1.0")
	tools.registerModuleGraph(srv)
	tool := srv.GetTool("module_graph")

	modRoot := t.TempDir()
	_, err := tool.Handler(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: "module_graph", Arguments: map[string]any{"module_root": modRoot}},
	})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	if len(runner.dirs) != 1 || runner.dirs[0] != modRoot {
		t.Fatalf("expected cmd.Dir=%s, got %v", modRoot, runner.dirs)
	}
}

func TestDetermineGovulncheckCommandBinaryPresent(t *testing.T) {
	originalLookup := lookupGovulncheckBinary
	defer func() { lookupGovulncheckBinary = originalLookup }()

	lookupGovulncheckBinary = func(name string) (string, error) {
		if name != "govulncheck" {
			return "", errors.New("unexpected binary")
		}
		return "/tmp/govulncheck", nil
	}

	cmd, args, fallback := determineGovulncheckCommand()
	if cmd != "/tmp/govulncheck" {
		t.Fatalf("expected /tmp/govulncheck, got %s", cmd)
	}
	if fallback {
		t.Fatalf("expected fallback=false when binary present")
	}
	if len(args) != 1 || args[0] != "./..." {
		t.Fatalf("unexpected args: %#v", args)
	}
}

func TestDetermineGovulncheckCommandFallback(t *testing.T) {
	originalLookup := lookupGovulncheckBinary
	defer func() { lookupGovulncheckBinary = originalLookup }()

	lookupGovulncheckBinary = func(string) (string, error) {
		return "", &exec.Error{Name: "govulncheck", Err: exec.ErrNotFound}
	}

	cmd, args, fallback := determineGovulncheckCommand()
	if cmd != "go" {
		t.Fatalf("expected go command, got %s", cmd)
	}
	if !fallback {
		t.Fatalf("expected fallback=true when binary missing")
	}
	expected := []string{"run", "golang.org/x/vuln/cmd/govulncheck@latest", "./..."}
	if len(args) != len(expected) {
		t.Fatalf("unexpected args length: %#v", args)
	}
	for i, exp := range expected {
		if args[i] != exp {
			t.Fatalf("arg %d mismatch, expected %s got %s", i, exp, args[i])
		}
	}
}
