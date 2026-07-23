// Package federation implements multi-module workspace federation for mcp-go-coding.
//
// Instead of binding a single gopls instance to a meta-root go.work (which forces
// a unified module graph and lets one repo's dependency conflict break diagnostics
// for every other repo), the federation runs one isolated gopls per Go module
// (GOWORK=off) and routes LSP requests by file URI.
//
// DiscoverModules is the entry point: it collects Go module root directories from
// explicit lists, .code-workspace multi-root files, go.work use directives, or the
// anchor directory itself. The registry (see registry.go, added in a later task)
// owns one lazily-started gopls client per discovered root.
//
// Federation is NOT a gopls-official term; it names this project's architecture of
// MCP-layer multi-gopls orchestration: one isolated gopls process per Go module
// (GOWORK=off), URI-based request routing, and merged workspace-symbol search.
package federation
