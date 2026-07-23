package client

import (
	"os"
	"strings"

	"github.com/ForeverSRC/mcp-go-coding/internal/goenv"
)

// buildGoplsEnv clones env and applies mcp-go-coding defaults:
//   - GOTOOLCHAIN defaults to "local" when not already set (keeps gopls from
//     transparently downloading toolchains).
//   - PATH is prefixed with `go env GOBIN` so gopls can resolve tools it shells
//     out to (e.g. go, difft) without relying on the user's interactive shell.
//
// When goWork is non-empty, GOWORK is set to that value. Federation passes
// "off" so each per-module gopls ignores any meta-root go.work and builds an
// isolated module graph; an empty goWork leaves GOWORK inherited from the
// parent process (single-module compatibility mode).
func buildGoplsEnv(env []string, goWork string) []string {
	cloned := append([]string(nil), env...)

	if goWork != "" {
		cloned = setEnv(cloned, "GOWORK", goWork)
	}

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

	goBin, err := goenv.GoBin()
	if err != nil || goBin == "" {
		return cloned
	}

	var currentPath string
	if pathIdx >= 0 {
		currentPath = strings.TrimPrefix(cloned[pathIdx], "PATH=")
	} else {
		currentPath = os.Getenv("PATH")
	}

	if strings.HasPrefix(currentPath, goBin) {
		return cloned
	}

	newPath := goBin
	if currentPath != "" {
		newPath = goBin + string(os.PathListSeparator) + currentPath
	}

	pathEntry := "PATH=" + newPath
	if pathIdx >= 0 {
		cloned[pathIdx] = pathEntry
	} else {
		cloned = append(cloned, pathEntry)
	}

	return cloned
}

// setEnv returns env with key=value set, replacing any existing entry for key.
// When key is absent the pair is appended.
func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	for i, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}
