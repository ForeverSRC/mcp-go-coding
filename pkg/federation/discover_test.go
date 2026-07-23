package federation

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// writeGoMod writes a minimal go.mod so the directory is recognized as a module root.
func writeGoMod(t *testing.T, dir, modulePath string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	content := "module " + modulePath + "\n\ngo 1.21\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(content), 0o644); err != nil {
		t.Fatalf("write go.mod in %s: %v", dir, err)
	}
}

// writeGoWork writes a go.work file with the given use directives (paths relative
// to the go.work directory).
func writeGoWork(t *testing.T, path string, uses []string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("go 1.21\n\n")
	for _, u := range uses {
		b.WriteString("use ")
		b.WriteString(u)
		b.WriteString("\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write go.work %s: %v", path, err)
	}
}

func writeCodeWorkspace(t *testing.T, path string, folderPaths []string) {
	t.Helper()
	var b strings.Builder
	b.WriteString(`{"folders":[`)
	for i, p := range folderPaths {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"path":`)
		b.WriteString(`"`)
		b.WriteString(p)
		b.WriteString(`"}`)
	}
	b.WriteString(`]}`)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestDiscoverModules_ExplicitModules(t *testing.T) {
	root := t.TempDir()
	modA := filepath.Join(root, "modA")
	modB := filepath.Join(root, "modB")
	writeGoMod(t, modA, "example.com/modA")
	writeGoMod(t, modB, "example.com/modB")

	roots, err := DiscoverModules(DiscoverOptions{
		ExplicitModules: []string{modA, modB},
	})
	if err != nil {
		t.Fatalf("DiscoverModules: %v", err)
	}
	sort.Strings(roots)

	want := []string{modA, modB}
	sort.Strings(want)
	if !equalStrings(roots, want) {
		t.Fatalf("got %v, want %v", roots, want)
	}
}

func TestDiscoverModules_ExplicitModuleNotAbsolute(t *testing.T) {
	_, err := DiscoverModules(DiscoverOptions{
		ExplicitModules: []string{"relative/path"},
	})
	if err == nil {
		t.Fatal("expected error for relative explicit module path")
	}
	if !strings.Contains(err.Error(), "must be absolute") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDiscoverModules_ExplicitModuleMissingGoMod(t *testing.T) {
	root := t.TempDir()
	bare := filepath.Join(root, "bare")
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := DiscoverModules(DiscoverOptions{
		ExplicitModules: []string{bare},
	})
	if err == nil {
		t.Fatal("expected error for explicit module without go.mod")
	}
	if !strings.Contains(err.Error(), "no go.mod") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDiscoverModules_CodeWorkspace(t *testing.T) {
	root := t.TempDir()
	modA := filepath.Join(root, "modA")
	modB := filepath.Join(root, "modB")
	writeGoMod(t, modA, "example.com/modA")
	writeGoMod(t, modB, "example.com/modB")

	ws := filepath.Join(root, "test.code-workspace")
	writeCodeWorkspace(t, ws, []string{"modA", "modB"})

	roots, err := DiscoverModules(DiscoverOptions{
		AnchorDir:     root,
		CodeWorkspace: ws,
	})
	if err != nil {
		t.Fatalf("DiscoverModules: %v", err)
	}
	sort.Strings(roots)
	want := []string{modA, modB}
	sort.Strings(want)
	if !equalStrings(roots, want) {
		t.Fatalf("got %v, want %v", roots, want)
	}
}

func TestDiscoverModules_CodeWorkspaceFolderWalksUpToGoMod(t *testing.T) {
	root := t.TempDir()
	modA := filepath.Join(root, "modA")
	writeGoMod(t, modA, "example.com/modA")
	sub := filepath.Join(modA, "internal", "foo")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	ws := filepath.Join(root, "test.code-workspace")
	writeCodeWorkspace(t, ws, []string{filepath.Join("modA", "internal", "foo")})

	roots, err := DiscoverModules(DiscoverOptions{
		AnchorDir:     root,
		CodeWorkspace: ws,
	})
	if err != nil {
		t.Fatalf("DiscoverModules: %v", err)
	}
	if len(roots) != 1 || roots[0] != modA {
		t.Fatalf("got %v, want [%s]", roots, modA)
	}
}

func TestDiscoverModules_CodeWorkspaceIgnoresGoWork(t *testing.T) {
	root := t.TempDir()
	// Anchor has a go.work but no go.mod of its own.
	writeGoWork(t, filepath.Join(root, "go.work"), []string{"./modA"})

	modA := filepath.Join(root, "modA")
	writeGoMod(t, modA, "example.com/modA")

	ws := filepath.Join(root, "test.code-workspace")
	writeCodeWorkspace(t, ws, []string{"modA"})

	roots, err := DiscoverModules(DiscoverOptions{
		AnchorDir:     root,
		CodeWorkspace: ws,
	})
	if err != nil {
		t.Fatalf("DiscoverModules: %v", err)
	}
	if len(roots) != 1 || roots[0] != modA {
		t.Fatalf("expected only modA, got %v", roots)
	}
}

func TestDiscoverModules_GoWorkUseList(t *testing.T) {
	root := t.TempDir()
	modA := filepath.Join(root, "modA")
	modB := filepath.Join(root, "modB")
	writeGoMod(t, modA, "example.com/modA")
	writeGoMod(t, modB, "example.com/modB")
	writeGoWork(t, filepath.Join(root, "go.work"), []string{"./modA", "./modB"})

	roots, err := DiscoverModules(DiscoverOptions{AnchorDir: root})
	if err != nil {
		t.Fatalf("DiscoverModules: %v", err)
	}
	sort.Strings(roots)
	want := []string{modA, modB}
	sort.Strings(want)
	if !equalStrings(roots, want) {
		t.Fatalf("got %v, want %v", roots, want)
	}
}

func TestDiscoverModules_GoWorkSkipsUseWithoutGoMod(t *testing.T) {
	root := t.TempDir()
	modA := filepath.Join(root, "modA")
	writeGoMod(t, modA, "example.com/modA")

	// modB is referenced in go.work but has no go.mod on disk.
	if err := os.MkdirAll(filepath.Join(root, "modB"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeGoWork(t, filepath.Join(root, "go.work"), []string{"./modA", "./modB"})

	roots, err := DiscoverModules(DiscoverOptions{AnchorDir: root})
	if err != nil {
		t.Fatalf("DiscoverModules: %v", err)
	}
	if len(roots) != 1 || roots[0] != modA {
		t.Fatalf("expected only modA, got %v", roots)
	}
}

func TestDiscoverModules_AnchorSingleModule(t *testing.T) {
	root := t.TempDir()
	writeGoMod(t, root, "example.com/anchor")

	roots, err := DiscoverModules(DiscoverOptions{AnchorDir: root})
	if err != nil {
		t.Fatalf("DiscoverModules: %v", err)
	}
	if len(roots) != 1 || roots[0] != root {
		t.Fatalf("got %v, want [%s]", roots, root)
	}
}

func TestDiscoverModules_DeduplicatesAcrossSources(t *testing.T) {
	root := t.TempDir()
	modA := filepath.Join(root, "modA")
	writeGoMod(t, modA, "example.com/modA")
	writeGoWork(t, filepath.Join(root, "go.work"), []string{"./modA"})

	ws := filepath.Join(root, "test.code-workspace")
	writeCodeWorkspace(t, ws, []string{"modA"})

	roots, err := DiscoverModules(DiscoverOptions{
		AnchorDir:       root,
		ExplicitModules: []string{modA},
		CodeWorkspace:   ws,
	})
	if err != nil {
		t.Fatalf("DiscoverModules: %v", err)
	}
	if len(roots) != 1 {
		t.Fatalf("expected dedup to 1 root, got %v", roots)
	}
}

func TestDiscoverModules_SortsByLengthDescending(t *testing.T) {
	root := t.TempDir()
	short := filepath.Join(root, "m")
	long := filepath.Join(root, "modA-deep")
	writeGoMod(t, short, "example.com/short")
	writeGoMod(t, long, "example.com/long")

	roots, err := DiscoverModules(DiscoverOptions{
		ExplicitModules: []string{short, long},
	})
	if err != nil {
		t.Fatalf("DiscoverModules: %v", err)
	}
	if len(roots) != 2 {
		t.Fatalf("got %v", roots)
	}
	if len(roots[0]) < len(roots[1]) {
		t.Fatalf("expected longest first, got %v", roots)
	}
}

func TestDiscoverModules_NoModulesDiscovered(t *testing.T) {
	root := t.TempDir()
	_, err := DiscoverModules(DiscoverOptions{AnchorDir: root})
	if err == nil {
		t.Fatal("expected error when no modules discovered")
	}
	if !strings.Contains(err.Error(), "no Go modules discovered") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDiscoverModules_NoAnchorNoExplicit(t *testing.T) {
	_, err := DiscoverModules(DiscoverOptions{})
	if err == nil {
		t.Fatal("expected error when no anchor and no explicit modules")
	}
}

func TestDiscoverModules_InvalidAnchor(t *testing.T) {
	_, err := DiscoverModules(DiscoverOptions{AnchorDir: "/this/does/not/exist/xyz"})
	if err == nil {
		t.Fatal("expected error for invalid anchor")
	}
}

func TestDiscoverModules_AutoDiscoversCodeWorkspace(t *testing.T) {
	root := t.TempDir()
	modA := filepath.Join(root, "modA")
	writeGoMod(t, modA, "example.com/modA")

	wsDir := filepath.Join(root, "projects", "workspaces")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(wsDir, "old.code-workspace")
	writeCodeWorkspace(t, old, []string{"../../modA"})
	new := filepath.Join(wsDir, "new.code-workspace")
	writeCodeWorkspace(t, new, []string{"../../modA"})

	// Make "new" newer than "old".
	past := time.Now().Add(-1 * time.Hour)
	_ = os.Chtimes(old, past, past)
	_ = os.Chtimes(new, time.Now(), time.Now())

	roots, err := DiscoverModules(DiscoverOptions{AnchorDir: root})
	if err != nil {
		t.Fatalf("DiscoverModules: %v", err)
	}
	if len(roots) != 1 || roots[0] != modA {
		t.Fatalf("got %v, want [%s]", roots, modA)
	}
}

func TestFindModuleRoot_IgnoresGoWork(t *testing.T) {
	root := t.TempDir()
	// Parent has go.work; child has go.mod. findModuleRoot must return the child,
	// not stop at the parent's go.work.
	writeGoWork(t, filepath.Join(root, "go.work"), []string{"./child"})
	child := filepath.Join(root, "child")
	writeGoMod(t, child, "example.com/child")

	got, ok := findModuleRoot(child)
	if !ok {
		t.Fatal("expected to find module root")
	}
	if got != child {
		t.Fatalf("got %q, want %q", got, child)
	}
}

func TestFindModuleRoot_NotFound(t *testing.T) {
	root := t.TempDir()
	if _, ok := findModuleRoot(root); ok {
		t.Fatal("expected false when no go.mod exists upward")
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
