package server

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Config controls the behaviour of the MCP <-> gopls bridge.
type Config struct {
	WorkspaceDir string
	GoplsPath    string

	// Modules is the explicit list of absolute Go module root paths
	// (MCP_GOPLS_MODULES / --modules). When non-empty, federation mode is
	// activated: one isolated gopls per module (GOWORK=off).
	Modules []string

	// CodeWorkspace is a .code-workspace file whose folders are scanned for
	// go.mod roots (--code-workspace). Also activates federation mode.
	CodeWorkspace string

	// FederationMode forces federation even with a single module. When any of
	// Modules / CodeWorkspace / FederationMode is set, the service runs one
	// gopls per discovered module; otherwise it falls back to the legacy
	// single-client mode (resolveWorkspace / findGoRoot) for backward compat.
	FederationMode bool

	LogFile         string
	LogJSON         bool
	LogLevel        slog.Level
	ShutdownTimeout time.Duration
	RPCTimeout      time.Duration
	FSWatch         bool
}

// DefaultConfig returns sensible defaults for local development.
func DefaultConfig() Config {
	return Config{
		WorkspaceDir:    ".",
		LogLevel:        slog.LevelInfo,
		LogJSON:         false,
		ShutdownTimeout: 15 * time.Second,
		RPCTimeout:      45 * time.Second,
	}
}

// Normalize validates and normalizes the configuration.
func (c *Config) Normalize() error {
	if c.WorkspaceDir == "" {
		c.WorkspaceDir = "."
	}

	abs, err := filepath.Abs(c.WorkspaceDir)
	if err != nil {
		return fmt.Errorf("resolve workspace dir: %w", err)
	}

	if stat, statErr := os.Stat(abs); statErr != nil || !stat.IsDir() {
		return fmt.Errorf("workspace dir invalid: %w", statErr)
	}
	c.WorkspaceDir = abs

	for _, m := range c.Modules {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if !filepath.IsAbs(m) {
			return fmt.Errorf("module path must be absolute: %q", m)
		}
		if _, err := os.Stat(filepath.Join(m, "go.mod")); err != nil {
			return fmt.Errorf("module %q has no go.mod: %w", m, err)
		}
	}

	if c.CodeWorkspace != "" {
		if _, err := os.Stat(c.CodeWorkspace); err != nil {
			return fmt.Errorf("code-workspace file invalid: %w", err)
		}
	}

	if c.ShutdownTimeout <= 0 {
		c.ShutdownTimeout = 15 * time.Second
	}
	if c.RPCTimeout <= 0 {
		c.RPCTimeout = 45 * time.Second
	}

	return nil
}
