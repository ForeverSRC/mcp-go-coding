package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"
)

type resourceDefinition struct {
	resource mcp.Resource
	handler  mcpsrv.ResourceHandlerFunc
}

func (s *Service) resourceDefinitions() []resourceDefinition {
	return []resourceDefinition{
		{
			resource: mcp.Resource{
				URI:         "resource://workspace/overview",
				Name:        "Workspace Overview",
				Description: "High-level summary of top-level directories and Go files. In federation mode, lists discovered modules with their gopls readiness and any go.work conflict.",
				MIMEType:    "application/json",
			},
			handler: s.handleWorkspaceOverview,
		},
		{
			resource: mcp.Resource{
				URI:         "resource://workspace/go.mod",
				Name:        "go.mod",
				Description: "Contents of the workspace go.mod file. In federation mode, returns a JSON listing of every module's go.mod path plus the first module's contents.",
				MIMEType:    "text/plain",
			},
			handler: s.handleGoModFile,
		},
	}
}

func (s *Service) registerResources() {
	if s.server == nil {
		return
	}

	for _, def := range s.resourceDefinitions() {
		s.server.AddResource(def.resource, def.handler)
	}
}

func (s *Service) handleWorkspaceOverview(ctx context.Context, request mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
	if s.shouldFederate() {
		text, err := s.buildFederationOverview()
		if err != nil {
			return nil, err
		}
		content := mcp.TextResourceContents{
			URI:      request.Params.URI,
			MIMEType: "application/json",
			Text:     text,
		}
		return []mcp.ResourceContents{content}, nil
	}

	summary, err := buildWorkspaceSummary(s.config.WorkspaceDir)
	if err != nil {
		return nil, err
	}

	content := mcp.TextResourceContents{
		URI:      request.Params.URI,
		MIMEType: "application/json",
		Text:     summary,
	}
	return []mcp.ResourceContents{content}, nil
}

// buildFederationOverview returns a JSON snapshot of the federated modules and
// their gopls readiness, plus a go_work_conflict note when the anchor directory
// contains a go.work (which federation deliberately ignores via per-module
// GOWORK=off).
func (s *Service) buildFederationOverview() (string, error) {
	type moduleEntry struct {
		Root    string `json:"root"`
		Module  string `json:"module"`
		Ready   bool   `json:"ready"`
		InitErr string `json:"init_err,omitempty"`
	}
	type overview struct {
		Anchor         string        `json:"anchor"`
		Federation     bool          `json:"federation"`
		Modules        []moduleEntry `json:"modules"`
		GoWorkConflict string        `json:"go_work_conflict,omitempty"`
	}

	modules := s.registry.Overview()
	entries := make([]moduleEntry, 0, len(modules))
	for _, m := range modules {
		entries = append(entries, moduleEntry{
			Root:    m.Root,
			Module:  m.Name,
			Ready:   m.Ready,
			InitErr: m.InitErr,
		})
	}

	ov := overview{
		Anchor:     s.config.WorkspaceDir,
		Federation: true,
		Modules:    entries,
	}
	if _, err := os.Stat(filepath.Join(s.config.WorkspaceDir, "go.work")); err == nil {
		ov.GoWorkConflict = "anchor contains a go.work; federation ignores it (per-module GOWORK=off)"
	}

	data, err := json.MarshalIndent(ov, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (s *Service) handleGoModFile(ctx context.Context, request mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
	if s.shouldFederate() {
		text, err := s.buildFederationGoMod()
		if err != nil {
			return nil, err
		}
		content := mcp.TextResourceContents{
			URI:      request.Params.URI,
			MIMEType: "application/json",
			Text:     text,
		}
		return []mcp.ResourceContents{content}, nil
	}

	goModPath := filepath.Join(s.config.WorkspaceDir, "go.mod")
	data, err := os.ReadFile(goModPath)
	if err != nil {
		return nil, fmt.Errorf("read go.mod: %w", err)
	}

	content := mcp.TextResourceContents{
		URI:      request.Params.URI,
		MIMEType: "text/plain",
		Text:     string(data),
	}
	return []mcp.ResourceContents{content}, nil
}

// buildFederationGoMod returns a JSON listing of every module's go.mod path
// plus the contents of the first module's go.mod, so agents can inspect module
// declarations across a federated workspace.
func (s *Service) buildFederationGoMod() (string, error) {
	type moduleGoMod struct {
		Root    string `json:"root"`
		Module  string `json:"module"`
		GoMod   string `json:"go_mod_path"`
		Content string `json:"go_mod_content,omitempty"`
	}
	type result struct {
		Modules []moduleGoMod `json:"modules"`
	}

	modules := s.registry.AllClients()
	out := result{Modules: make([]moduleGoMod, 0, len(modules))}
	for i, m := range modules {
		entry := moduleGoMod{Root: m.Root, Module: m.Name, GoMod: filepath.Join(m.Root, "go.mod")}
		// Include full contents for the first module only to keep the payload bounded.
		if i == 0 {
			if data, err := os.ReadFile(entry.GoMod); err == nil {
				entry.Content = string(data)
			}
		}
		out.Modules = append(out.Modules, entry)
	}

	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func buildWorkspaceSummary(root string) (string, error) {
	type summary struct {
		Root        string   `json:"root"`
		Directories []string `json:"directories"`
		GoFiles     []string `json:"go_files"`
	}

	dirEntries, err := os.ReadDir(root)
	if err != nil {
		return "", fmt.Errorf("read workspace: %w", err)
	}

	result := summary{
		Root: root,
	}

	for _, entry := range dirEntries {
		name := entry.Name()
		if entry.IsDir() {
			result.Directories = append(result.Directories, name)
		} else if filepath.Ext(name) == ".go" {
			result.GoFiles = append(result.GoFiles, name)
		}
		if len(result.Directories) >= 10 && len(result.GoFiles) >= 10 {
			break
		}
	}

	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}
