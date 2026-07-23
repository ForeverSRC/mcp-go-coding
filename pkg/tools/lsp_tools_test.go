package tools

import (
	"errors"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/client"
)

func TestGetArguments(t *testing.T) {
	request := mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Arguments: map[string]any{"key": "value"},
		},
	}
	args, err := getArguments(request)
	if err != nil {
		t.Fatalf("getArguments returned error: %v", err)
	}
	if args["key"] != "value" {
		t.Fatalf("unexpected argument value: %#v", args["key"])
	}
}

func TestCommandFailureResultIncludesStderr(t *testing.T) {
	tools := NewLSPTools(nil, ".")
	cmdResult := commandResult{
		Command:  []string{"go", "test", "./..."},
		ExitCode: 2,
		Stderr:   "line 1 failed\nline 2 detail",
	}

	result, err := tools.commandFailureResult("", cmdResult, errors.New("exit status 2"))
	if err != nil {
		t.Fatalf("commandFailureResult returned error: %v", err)
	}

	if !result.IsError {
		t.Fatal("expected error result")
	}
	if len(result.Content) == 0 {
		t.Fatal("expected text content")
	}

	textContent, ok := result.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", result.Content[0])
	}

	if !strings.Contains(textContent.Text, "line 1 failed") {
		t.Fatalf("stderr not included in error text: %q", textContent.Text)
	}
	if !strings.Contains(textContent.Text, "exit code 2") {
		t.Fatalf("exit code missing from error text: %q", textContent.Text)
	}
}

func TestClientForURI_UsesResolverWhenSet(t *testing.T) {
	stub := &fakeLSPClient{}
	tools := NewLSPTools(nil, "/workspace")
	tools.SetClientResolver(func(uri string) (client.LSPClient, error) {
		if uri != "file:///workspace/foo.go" {
			t.Fatalf("unexpected uri: %s", uri)
		}
		return stub, nil
	})

	got, err := tools.clientForURI("file:///workspace/foo.go")
	if err != nil {
		t.Fatalf("clientForURI: %v", err)
	}
	if got != stub {
		t.Fatal("expected resolver-returned client")
	}
}

func TestClientForURI_FallsBackToGetter(t *testing.T) {
	stub := &fakeLSPClient{}
	tools := NewLSPTools(stub, "/workspace")

	got, err := tools.clientForURI("file:///workspace/foo.go")
	if err != nil {
		t.Fatalf("clientForURI: %v", err)
	}
	if got != stub {
		t.Fatal("expected fallback to shared client")
	}
}

func TestClientForURI_NilClientError(t *testing.T) {
	tools := NewLSPTools(nil, "/workspace")
	if _, err := tools.clientForURI("file:///workspace/foo.go"); err == nil {
		t.Fatal("expected error when no client available")
	}
}

func TestClientForURI_PropagatesResolverError(t *testing.T) {
	tools := NewLSPTools(nil, "/workspace")
	tools.SetClientResolver(func(uri string) (client.LSPClient, error) {
		return nil, errors.New("no module found")
	})
	if _, err := tools.clientForURI("file:///elsewhere/x.go"); err == nil {
		t.Fatal("expected resolver error to propagate")
	}
}

func TestModuleRootForURI_UsesResolverWhenSet(t *testing.T) {
	tools := NewLSPTools(nil, "/workspace")
	tools.SetModuleResolver(func(uri string) (string, error) {
		return "/modules/modA", nil
	})
	got, err := tools.moduleRootForURI("file:///modules/modA/foo.go")
	if err != nil {
		t.Fatalf("moduleRootForURI: %v", err)
	}
	if got != "/modules/modA" {
		t.Fatalf("expected /modules/modA, got %q", got)
	}
}

func TestModuleRootForURI_FallsBackToWorkspace(t *testing.T) {
	tools := NewLSPTools(nil, "/workspace")
	got, err := tools.moduleRootForURI("file:///anywhere/foo.go")
	if err != nil {
		t.Fatalf("moduleRootForURI: %v", err)
	}
	if got != "/workspace" {
		t.Fatalf("expected workspace fallback, got %q", got)
	}
}
