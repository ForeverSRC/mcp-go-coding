package federation

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
)

// DiscoverOptions configures module discovery.
type DiscoverOptions struct {
	// AnchorDir is the --workspace / meta root. It anchors go.work discovery,
	// code-workspace auto-discovery, and the single-module fallback. May be
	// empty when ExplicitModules fully specifies the federation.
	AnchorDir string

	// ExplicitModules is the list of absolute module root paths from
	// MCP_GOPLS_MODULES / --modules. Each must contain a go.mod.
	ExplicitModules []string

	// CodeWorkspace is the path to a .code-workspace file whose folders[] are
	// scanned for go.mod roots. When empty, DiscoverModules auto-discovers the
	// most recently modified .code-workspace under {AnchorDir}/projects/workspaces.
	CodeWorkspace string
}

// DiscoverModules collects Go module root directories by priority:
//  1. ExplicitModules (validated; each must contain go.mod)
//  2. CodeWorkspace folder roots (each folder walked up to its go.mod)
//  3. go.work use directives at {AnchorDir}/go.work (fallback source)
//  4. AnchorDir itself, if it contains a go.mod (single-module fallback)
//
// Roots are deduplicated and sorted by path length descending (ties broken
// alphabetically) so callers performing longest-prefix URI matching can iterate
// in order. Returns an error if no modules are discovered or an explicit input
// is invalid.
func DiscoverModules(opts DiscoverOptions) ([]string, error) {
	anchor, err := resolveAnchor(opts.AnchorDir)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{})
	var roots []string
	add := func(root string) {
		root = filepath.Clean(root)
		if root == "" {
			return
		}
		if _, ok := seen[root]; ok {
			return
		}
		seen[root] = struct{}{}
		roots = append(roots, root)
	}

	// 1. Explicit modules — user-provided, so invalid paths are hard errors.
	for _, raw := range opts.ExplicitModules {
		m := strings.TrimSpace(raw)
		if m == "" {
			continue
		}
		if !filepath.IsAbs(m) {
			return nil, fmt.Errorf("explicit module path must be absolute: %q", m)
		}
		if !fileExists(filepath.Join(m, "go.mod")) {
			return nil, fmt.Errorf("explicit module has no go.mod: %q", m)
		}
		add(m)
	}

	// 2. .code-workspace multi-root folders.
	wsPath := opts.CodeWorkspace
	if wsPath == "" && anchor != "" {
		if auto, ok := autoDiscoverCodeWorkspace(anchor); ok {
			wsPath = auto
		}
	}
	if wsPath != "" {
		wsRoots, err := modulesFromCodeWorkspace(wsPath)
		if err != nil {
			return nil, fmt.Errorf("parse code-workspace %q: %w", wsPath, err)
		}
		for _, r := range wsRoots {
			add(r)
		}
	}

	// 3. go.work use directives — downgraded to one source among many.
	if anchor != "" {
		goWorkPath := filepath.Join(anchor, "go.work")
		if fileExists(goWorkPath) {
			workRoots, err := modulesFromGoWork(goWorkPath)
			if err != nil {
				return nil, fmt.Errorf("parse go.work %q: %w", goWorkPath, err)
			}
			for _, r := range workRoots {
				add(r)
			}
		}
	}

	// 4. Anchor itself as a single-module fallback.
	if anchor != "" && fileExists(filepath.Join(anchor, "go.mod")) {
		add(anchor)
	}

	if len(roots) == 0 {
		if anchor != "" {
			return nil, fmt.Errorf("no Go modules discovered under anchor %q", anchor)
		}
		return nil, fmt.Errorf("no Go modules discovered (no anchor and no explicit modules)")
	}

	sort.Slice(roots, func(i, j int) bool {
		if len(roots[i]) != len(roots[j]) {
			return len(roots[i]) > len(roots[j])
		}
		return roots[i] < roots[j]
	})
	return roots, nil
}

// resolveAnchor absolutizes and validates the anchor directory.
// An empty anchor is preserved (callers may rely solely on ExplicitModules).
func resolveAnchor(anchor string) (string, error) {
	if strings.TrimSpace(anchor) == "" {
		return "", nil
	}
	abs, err := filepath.Abs(anchor)
	if err != nil {
		return "", fmt.Errorf("resolve anchor dir: %w", err)
	}
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		return "", fmt.Errorf("anchor directory invalid: %q", abs)
	}
	return abs, nil
}

// codeWorkspaceFile is the minimal subset of a .code-workspace JSON file.
type codeWorkspaceFile struct {
	Folders []struct {
		Path string `json:"path"`
	} `json:"folders"`
}

// modulesFromCodeWorkspace parses a .code-workspace file and returns the go.mod
// root for each folder. Folder paths are resolved relative to the workspace file
// and walked upward to the nearest go.mod (go.work is intentionally ignored).
func modulesFromCodeWorkspace(wsPath string) ([]string, error) {
	data, err := os.ReadFile(wsPath)
	if err != nil {
		return nil, fmt.Errorf("read code-workspace: %w", err)
	}

	var parsed codeWorkspaceFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("parse code-workspace JSON: %w", err)
	}

	wsDir := filepath.Dir(wsPath)
	var roots []string
	for _, folder := range parsed.Folders {
		p := strings.TrimSpace(folder.Path)
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(wsDir, p)
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		root, ok := findModuleRoot(abs)
		if !ok {
			continue
		}
		roots = append(roots, root)
	}
	return roots, nil
}

// modulesFromGoWork parses a go.work file and returns the on-disk directories
// listed in its use directives that actually contain a go.mod.
func modulesFromGoWork(goWorkPath string) ([]string, error) {
	data, err := os.ReadFile(goWorkPath)
	if err != nil {
		return nil, fmt.Errorf("read go.work: %w", err)
	}

	work, err := modfile.ParseWork(goWorkPath, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse go.work: %w", err)
	}

	base := filepath.Dir(goWorkPath)
	var roots []string
	for _, use := range work.Use {
		if use == nil {
			continue
		}
		dir := use.Path
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(base, dir)
		}
		dir = filepath.Clean(dir)
		if fileExists(filepath.Join(dir, "go.mod")) {
			roots = append(roots, dir)
		}
	}
	return roots, nil
}

// autoDiscoverCodeWorkspace finds the most recently modified .code-workspace file
// under {anchorDir}/projects/workspaces. Returns false when the directory is
// absent or contains no matching files.
func autoDiscoverCodeWorkspace(anchorDir string) (string, bool) {
	dir := filepath.Join(anchorDir, "projects", "workspaces")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}

	var newestPath string
	var newestMod time.Time
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".code-workspace") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(newestMod) {
			newestMod = info.ModTime()
			newestPath = filepath.Join(dir, entry.Name())
		}
	}
	return newestPath, newestPath != ""
}

// findModuleRoot walks upward from start looking for a directory containing
// go.mod. Unlike client.findGoRoot, it NEVER stops at a go.work — federation
// must isolate each module from the meta-root go.work. Returns false when no
// go.mod is found before the filesystem root.
func findModuleRoot(start string) (string, bool) {
	current := filepath.Clean(start)
	for {
		if fileExists(filepath.Join(current, "go.mod")) {
			return current, true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", false
		}
		current = parent
	}
}

// fileExists reports whether a path exists (file or directory).
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
