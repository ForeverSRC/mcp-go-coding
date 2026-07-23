package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/ForeverSRC/mcp-go-coding/internal/goenv"
	"github.com/ForeverSRC/mcp-go-coding/pkg/federation"
	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/client"
	"github.com/ForeverSRC/mcp-go-coding/pkg/search"
)

type commandRunner func(*LSPTools, context.Context, *server.MCPServer, mcp.ProgressToken, string, string, ...string) (commandResult, error)

// SymbolSearcher fans a workspace-symbol query out across all federated modules.
// Set in federation mode; when nil, search_workspace_symbols falls back to the
// single shared client (single-module compatibility mode).
type SymbolSearcher func(ctx context.Context, query string, opts federation.SymbolSearchOpts) ([]federation.EnrichedSymbol, bool, error)

type LSPTools struct {
	client         client.LSPClient
	clientGetter   func() client.LSPClient
	clientResolver func(string) (client.LSPClient, error)
	moduleResolver func(string) (string, error)
	resetFunc      func(error) bool
	searcher       search.Searcher
	symbolSearcher SymbolSearcher
	workspaceDir   string
	commandRunner  commandRunner
}

func NewLSPTools(lspClient client.LSPClient, workspaceDir string) *LSPTools {
	return &LSPTools{
		client:        lspClient,
		clientGetter:  func() client.LSPClient { return lspClient },
		resetFunc:     func(error) bool { return false },
		workspaceDir:  workspaceDir,
		commandRunner: defaultCommandRunner,
	}
}

func (t *LSPTools) SetClientGetter(getter func() client.LSPClient) {
	t.clientGetter = getter
}

// SetClientResolver installs a URI→client router used in federation mode.
// When set, clientForURI delegates to it so each file URI reaches the owning
// module's lazily-started gopls. When unset, clientForURI falls back to the
// single shared client (single-module compatibility mode).
func (t *LSPTools) SetClientResolver(resolver func(string) (client.LSPClient, error)) {
	t.clientResolver = resolver
}

// SetModuleResolver installs a URI→module-root router used in federation mode
// so per-module commands (go mod tidy, govulncheck, module_graph) run in the
// correct module directory. When unset, moduleRootForURI falls back to the
// workspace directory.
func (t *LSPTools) SetModuleResolver(resolver func(string) (string, error)) {
	t.moduleResolver = resolver
}

func (t *LSPTools) SetResetFunc(resetFunc func(error) bool) {
	t.resetFunc = resetFunc
}

func (t *LSPTools) SetSearcher(searcher search.Searcher) {
	t.searcher = searcher
}

// SetSymbolSearcher installs the federation-wide symbol searcher used by
// search_workspace_symbols in federation mode. When unset, the tool falls back
// to querying the single shared client.
func (t *LSPTools) SetSymbolSearcher(s SymbolSearcher) {
	t.symbolSearcher = s
}

func (t *LSPTools) getClient() client.LSPClient {
	if t.clientGetter != nil {
		return t.clientGetter()
	}
	return t.client
}

// clientForURI resolves the LSP client that owns a file URI. In federation
// mode the injected clientResolver routes to the owning module's gopls;
// otherwise it falls back to the single shared client. Returns an error when
// no client is available so callers can surface a clear message.
func (t *LSPTools) clientForURI(uri string) (client.LSPClient, error) {
	if t.clientResolver != nil {
		return t.clientResolver(uri)
	}
	c := t.getClient()
	if c == nil {
		return nil, errors.New("LSP client not initialized")
	}
	return c, nil
}

// moduleRootForURI resolves the on-disk module root owning a file URI. In
// federation mode the injected moduleResolver returns the owning module's
// root; otherwise it falls back to the workspace directory.
func (t *LSPTools) moduleRootForURI(uri string) (string, error) {
	if t.moduleResolver != nil {
		return t.moduleResolver(uri)
	}
	return t.workspaceDir, nil
}

func (t *LSPTools) handleLSPError(err error) error {
	if err != nil {
		if t.resetFunc != nil && t.resetFunc(err) {
			return fmt.Errorf("LSP error (client reinitialized, please try again): %w", err)
		}

		return fmt.Errorf("LSP error: %w", err)
	}
	return nil
}

func (t *LSPTools) Register(s *server.MCPServer) {
	t.registerNavigationTools(s)
	t.registerDiagnosticsTools(s)
	t.registerInsightTools(s)
	t.registerTestingTools(s)
	t.registerRefactorTools(s)
	t.registerWorkspaceTools(s)
	t.registerImplementsTools(s)
	t.registerOutlineTool(s)
}

func convertPathToURI(path string) string {
	if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err == nil {
			path = filepath.Join(cwd, path)
		}
	}

	path = filepath.Clean(path)

	if !strings.HasPrefix(path, "file://") {
		if filepath.Separator == '\\' {
			path = strings.ReplaceAll(path, "\\", "/")
			if len(path) >= 2 && path[1] == ':' {
				drive := strings.ToLower(string(path[0]))
				path = "/" + drive + ":" + path[2:]
			}
			path = "/" + strings.TrimPrefix(path, "/")
		}
		path = "file://" + path
	}

	return path
}

func getArguments(request mcp.CallToolRequest) (map[string]any, error) {
	args := request.GetArguments()
	if args == nil {
		return nil, errors.New("arguments must be an object")
	}
	return args, nil
}

func getStringArg(args map[string]any, key string) (string, error) {
	val, ok := args[key]
	if !ok {
		return "", fmt.Errorf("%s argument is required", key)
	}
	str, ok := val.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", key)
	}
	return str, nil
}

func getIntArg(args map[string]any, key string) (int, error) {
	val, ok := args[key]
	if !ok {
		return 0, fmt.Errorf("%s argument is required", key)
	}
	switch v := val.(type) {
	case float64:
		return int(v), nil
	case int:
		return v, nil
	default:
		return 0, fmt.Errorf("%s must be a number", key)
	}
}

func getOptionalIntArg(args map[string]any, key string, defaultValue int) (int, error) {
	val, ok := args[key]
	if !ok || val == nil {
		return defaultValue, nil
	}
	switch v := val.(type) {
	case float64:
		return int(v), nil
	case int:
		return v, nil
	default:
		return 0, fmt.Errorf("%s must be a number", key)
	}
}

func getOptionalBoolArg(args map[string]any, key string, defaultValue bool) (bool, error) {
	val, ok := args[key]
	if !ok || val == nil {
		return defaultValue, nil
	}
	boolVal, ok := val.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be a boolean", key)
	}
	return boolVal, nil
}

// isPositionError checks if an LSP error is related to an invalid position.
// These errors typically occur when the provided line/character don't match
// any identifier, often due to incorrect 0-indexed vs 1-indexed calculation.
func isPositionError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "no identifier found") ||
		strings.Contains(msg, "column is beyond end of line") ||
		strings.Contains(msg, "position out of range")
}

type commandResult struct {
	Command  []string `json:"command"`
	ExitCode int      `json:"exit_code"`
	Stdout   string   `json:"stdout"`
	Stderr   string   `json:"stderr"`
	Duration string   `json:"duration"`
}

func (t *LSPTools) runCommand(ctx context.Context, srv *server.MCPServer, token mcp.ProgressToken, name string, args ...string) (commandResult, error) {
	return t.runCommandIn(ctx, srv, token, "", name, args...)
}

// runCommandIn runs a command with cmd.Dir set to dir when non-empty; an empty
// dir falls back to the workspace directory (single-module compatibility).
func (t *LSPTools) runCommandIn(ctx context.Context, srv *server.MCPServer, token mcp.ProgressToken, dir, name string, args ...string) (commandResult, error) {
	return t.commandRunner(t, ctx, srv, token, dir, name, args...)
}

func defaultCommandRunner(t *LSPTools, ctx context.Context, srv *server.MCPServer, token mcp.ProgressToken, dir, name string, args ...string) (commandResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	} else if t.workspaceDir != "" {
		cmd.Dir = t.workspaceDir
	}
	cmd.Env = ensureLocalToolchainEnv(os.Environ())

	var stdout, stderr bytes.Buffer
	stdoutEmitter := newLineEmitter(ctx, srv, token, "stdout")
	stderrEmitter := newLineEmitter(ctx, srv, token, "stderr")
	cmd.Stdout = io.MultiWriter(&stdout, stdoutEmitter)
	cmd.Stderr = io.MultiWriter(&stderr, stderrEmitter)

	start := time.Now()
	err := cmd.Run()
	duration := time.Since(start)

	stdoutEmitter.flush()
	stderrEmitter.flush()

	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}

	result := commandResult{
		Command:  append([]string{name}, args...),
		ExitCode: exitCode,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Duration: duration.String(),
	}

	if err != nil {
		return result, err
	}
	return result, nil
}

type lineEmitter struct {
	ctx    context.Context
	srv    *server.MCPServer
	token  mcp.ProgressToken
	stream string
	buf    bytes.Buffer
}

func newLineEmitter(ctx context.Context, srv *server.MCPServer, token mcp.ProgressToken, stream string) *lineEmitter {
	return &lineEmitter{
		ctx:    ctx,
		srv:    srv,
		token:  token,
		stream: stream,
	}
}

func (e *lineEmitter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		if idx := bytes.IndexByte(p, '\n'); idx >= 0 {
			e.buf.Write(p[:idx])
			e.emitLine(e.buf.String())
			e.buf.Reset()
			p = p[idx+1:]
			continue
		}
		e.buf.Write(p)
		break
	}
	return total, nil
}

func (e *lineEmitter) emitLine(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	sendProgressNotification(e.ctx, e.srv, e.token, fmt.Sprintf("[%s] %s", e.stream, line))
}

func (e *lineEmitter) flush() {
	if e.buf.Len() == 0 {
		return
	}
	e.emitLine(e.buf.String())
	e.buf.Reset()
}

func ensureLocalToolchainEnv(env []string) []string {
	cloned := append([]string(nil), env...)
	hasGoto := false
	pathIdx := -1

	for i, kv := range cloned {
		if strings.HasPrefix(kv, "GOTOOLCHAIN=") {
			hasGoto = true
		}
		if strings.HasPrefix(kv, "PATH=") {
			pathIdx = i
		}
	}

	if !hasGoto {
		cloned = append(cloned, "GOTOOLCHAIN=local")
	}

	currentPath := os.Getenv("PATH")
	if pathIdx >= 0 {
		currentPath = strings.TrimPrefix(cloned[pathIdx], "PATH=")
	}

	updatedPath := prependPreferredGoBins(currentPath)
	pathEntry := "PATH=" + updatedPath
	if pathIdx >= 0 {
		cloned[pathIdx] = pathEntry
	} else {
		cloned = append(cloned, pathEntry)
	}

	return cloned
}

func prependPreferredGoBins(pathValue string) string {
	preferred := preferredGoBinDirs()
	if len(preferred) == 0 {
		return pathValue
	}

	entries := splitPathEntries(pathValue)
	seen := make(map[string]struct{}, len(entries)+len(preferred))
	var result []string

	add := func(entry string) {
		if entry == "" {
			return
		}
		entry = filepath.Clean(entry)
		if _, ok := seen[entry]; ok {
			return
		}
		seen[entry] = struct{}{}
		result = append(result, entry)
	}

	for _, dir := range preferred {
		add(dir)
	}
	for _, entry := range entries {
		add(entry)
	}

	return strings.Join(result, string(os.PathListSeparator))
}

func preferredGoBinDirs() []string {
	candidates := []string{
		filepath.Join("/usr/local/go", "bin"),
	}

	if goBin, err := goenv.GoBin(); err == nil && goBin != "" {
		candidates = append(candidates, goBin)
	}

	var dirs []string
	seen := make(map[string]struct{}, len(candidates))
	for _, dir := range candidates {
		dir = filepath.Clean(dir)
		if dir == "" {
			continue
		}
		if _, ok := seen[dir]; ok {
			continue
		}
		seen[dir] = struct{}{}
		if hasGoBinary(dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

func hasGoBinary(dir string) bool {
	if dir == "" {
		return false
	}
	goPath := filepath.Join(dir, "go")
	if runtime.GOOS == "windows" {
		goPath += ".exe"
	}
	if info, err := os.Stat(goPath); err == nil && !info.IsDir() {
		return true
	}
	return false
}

func splitPathEntries(pathValue string) []string {
	if strings.TrimSpace(pathValue) == "" {
		return nil
	}
	return strings.Split(pathValue, string(os.PathListSeparator))
}

func (t *LSPTools) commandFailureResult(action string, result commandResult, err error) (*mcp.CallToolResult, error) {
	message := buildCommandErrorMessage(action, result, err)
	return mcp.NewToolResultError(message), nil
}

func buildCommandErrorMessage(action string, result commandResult, err error) string {
	var builder strings.Builder

	name := strings.TrimSpace(action)
	if name == "" {
		name = strings.Join(result.Command, " ")
		name = strings.TrimSpace(name)
	}
	if name == "" {
		name = "command"
	}

	builder.WriteString(fmt.Sprintf("%s failed", name))
	if result.ExitCode != 0 {
		builder.WriteString(fmt.Sprintf(" (exit code %d)", result.ExitCode))
	}
	if err != nil {
		builder.WriteString(fmt.Sprintf(": %v", err))
	}

	if stderr := strings.TrimSpace(result.Stderr); stderr != "" {
		builder.WriteString("\nstderr:\n")
		builder.WriteString(limitOutputLines(stderr, 20))
	}
	return builder.String()
}

func limitOutputLines(output string, max int) string {
	if max <= 0 {
		return output
	}
	lines := strings.Split(output, "\n")
	if len(lines) <= max {
		return output
	}
	truncated := append([]string{"... (stderr truncated) ..."}, lines[len(lines)-max:]...)
	return strings.Join(truncated, "\n")
}
