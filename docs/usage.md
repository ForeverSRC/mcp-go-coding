# mcp-go-coding Usage Guide

> This project is a fork of [hloiseau/mcp-gopls](https://github.com/hloiseau/mcp-gopls).

## Configure the server

```bash
# Run inside your Go repo
mcp-go-coding \
  --workspace /path/to/repo \
  --log-level debug \
  --rpc-timeout 60s
```

> **Note:** `mcp-go-coding` ensures `GOTOOLCHAIN=local` for the embedded `gopls` process so that it can run even when the requested Go toolchain hasn't been published yet. Export your own `GOTOOLCHAIN` before starting the server if you prefer a different setting.

Environment variables:

|Variable|Purpose|
|---|---|
|`MCP_GOPLS_WORKSPACE`|Default workspace root|
|`MCP_GOPLS_BIN`|Path to `gopls` binary|
|`MCP_GOPLS_LOG_FILE`|Optional log file|
|`MCP_GOPLS_LOG_LEVEL`|debug, info, warn, error|
|`MCP_GOPLS_RPC_TIMEOUT`|LSP call timeout|
|`MCP_GOPLS_SHUTDOWN_TIMEOUT`|Graceful shutdown timeout|
|`MCP_GOPLS_FS_WATCH`|Enable filesystem watching (`true` to enable)|
|`MCP_GOPLS_MODULES`|Comma-separated absolute Go module paths to federate|
|`MCP_GOPLS_CODE_WORKSPACE`|Path to a `.code-workspace` file to scan for module roots|
|`MCP_GOPLS_FEDERATION`|Force federation mode (`true`/`false`)|

## Multi-module federation

When your work spans several Go repositories that can't share a single `go.work` (conflicting dependency versions, modules kept out of a meta-root workspace), enable federation mode to run one isolated `gopls` per module:

```bash
mcp-go-coding \
  --workspace /repos \
  --modules /repos/service-a,/repos/service-b \
  --fs-watch
```

Federation is active when `--modules`, `--code-workspace`, or `--federation` is set. Each module gets its own lazily-started `gopls` with `GOWORK=off` (a meta-root `go.work` is deliberately ignored). File-level tools route by `file_uri`; `search_workspace_symbols` and `code_search` fan out across all modules and merge. `find_implementations`, `run_go_mod_tidy`, `run_govulncheck`, and `module_graph` accept an optional `module_root` to scope execution.

In federation mode `resource://workspace/overview` lists every module with its `ready` state and a `go_work_conflict` note when the anchor has a `go.work`. Without federation flags, the single-module behavior is unchanged. See the README [Multi-Module Federation](../README.md#multi-module-federation) section for details.

## Resource & prompt catalog

|Resource URI|Description|
|---|---|
|`resource://workspace/overview`|JSON summary of top-level directories & Go files; in federation mode, lists modules with readiness and `go.work` conflict|
|`resource://workspace/go.mod`|Raw contents of go.mod; in federation mode, JSON listing of every module's go.mod path plus the first module's contents|

|Prompt|Description|Arguments|
|---|---|---|
|`summarize_diagnostics`|Summarize diagnostics into actionable guidance|none|
|`refactor_plan`|Produce a quick refactor checklist based on diagnostics JSON|`diagnostics`|

## Recommended workflow

1. Read `resource://workspace/overview` to understand layout.
2. Start with `code_search` for fuzzy or natural-language code discovery.
3. Use `file_outline`, `go_to_definition`, and `find_references` to narrow to precise symbols and line ranges.
4. Use `check_diagnostics` > feed diagnostics into `summarize_diagnostics` prompt when fixing problems.
5. Run `run_go_test` or `analyze_coverage` to validate fixes, then use `format_document` / `rename_symbol` / `list_code_actions` for refactors.
6. Finish with `run_go_mod_tidy`, `run_govulncheck`, and `module_graph` to keep dependencies healthy.
