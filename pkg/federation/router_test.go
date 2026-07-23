package federation

import (
	"strings"
	"testing"
)

func TestResolveModule_LongestPrefixWins(t *testing.T) {
	parent := &Module{Root: "/repos"}
	svcA := &Module{Root: "/repos/service-a"}
	svcB := &Module{Root: "/repos/service-b"}

	// Unsorted input to verify order-independence.
	modules := []*Module{parent, svcA, svcB}

	uri := "file:///repos/service-a/internal/foo/bar.go"
	got := resolveModule(modules, uri)
	if got != svcA {
		t.Fatalf("got %q, want /repos/service-a", gotRoot(got))
	}
}

func TestResolveModule_PathEqualsRoot(t *testing.T) {
	modA := &Module{Root: "/work/modA"}
	modules := []*Module{modA}

	// A URI pointing exactly at the module root directory (e.g. a file named
	// go.mod at the root) still resolves to that module.
	uri := "file:///work/modA"
	got := resolveModule(modules, uri)
	if got != modA {
		t.Fatalf("got %q, want /work/modA", gotRoot(got))
	}
}

func TestResolveModule_NoFalsePrefixMatch(t *testing.T) {
	// Root "/repos/service" must NOT match path "/repos/service-a/..." — the
	// separator guard prevents this.
	short := &Module{Root: "/repos/service"}
	long := &Module{Root: "/repos/service-a"}
	modules := []*Module{short, long}

	uri := "file:///repos/service-a/internal/foo.go"
	got := resolveModule(modules, uri)
	if got != long {
		t.Fatalf("got %q, want /repos/service-a (not /repos/service)", gotRoot(got))
	}
}

func TestResolveModule_NoMatchReturnsNil(t *testing.T) {
	modA := &Module{Root: "/work/modA"}
	modules := []*Module{modA}

	uri := "file:///other/place/main.go"
	if got := resolveModule(modules, uri); got != nil {
		t.Fatalf("expected nil, got %q", gotRoot(got))
	}
}

func TestResolveModule_InvalidURIReturnsNil(t *testing.T) {
	modA := &Module{Root: "/work/modA"}
	modules := []*Module{modA}

	if got := resolveModule(modules, "not-a-uri"); got != nil {
		t.Fatalf("expected nil for invalid URI, got %q", gotRoot(got))
	}
}

func TestResolveModule_CaseSensitive(t *testing.T) {
	// Filesystem paths are case-sensitive on POSIX; ensure matching respects
	// exact root casing rather than lowercasing.
	modA := &Module{Root: "/work/ModA"}
	modules := []*Module{modA}

	if got := resolveModule(modules, "file:///work/moda/foo.go"); got != nil {
		t.Fatalf("expected nil for case-mismatched path, got %q", gotRoot(got))
	}

	got := resolveModule(modules, "file:///work/ModA/foo.go")
	if got != modA {
		t.Fatalf("got %q, want /work/ModA", gotRoot(got))
	}
}

func TestNoModuleError_ListsRoots(t *testing.T) {
	modules := []*Module{
		{Root: "/work/modA"},
		{Root: "/work/modB"},
	}
	err := noModuleError("file:///elsewhere/x.go", modules)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "/work/modA") || !strings.Contains(msg, "/work/modB") {
		t.Fatalf("error should list both roots: %s", msg)
	}
	if !strings.Contains(msg, "no module found") {
		t.Fatalf("error should mention no module found: %s", msg)
	}
}

func TestNoModuleError_NoModules(t *testing.T) {
	err := noModuleError("file:///x.go", nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "none") {
		t.Fatalf("error should say none when no modules: %s", err.Error())
	}
}

func TestPathHasRootPrefix(t *testing.T) {
	cases := []struct {
		path, root string
		want       bool
	}{
		{"/a/b", "/a/b", true},
		{"/a/b/c", "/a/b", true},
		{"/a/b-c", "/a/b", false}, // separator guard
		{"/a/bc", "/a/b", false},
		{"/a/b", "/a/b/c", false},
		{"/different", "/a/b", false},
	}
	for _, c := range cases {
		got := pathHasRootPrefix(c.path, c.root)
		if got != c.want {
			t.Errorf("pathHasRootPrefix(%q, %q) = %v, want %v", c.path, c.root, got, c.want)
		}
	}
}

func gotRoot(m *Module) string {
	if m == nil {
		return "<nil>"
	}
	return m.Root
}
