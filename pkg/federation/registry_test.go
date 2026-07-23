package federation

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/client"
	"github.com/ForeverSRC/mcp-go-coding/pkg/lsp/protocol"
)

// fakeClient is a no-op LSPClient used to verify registry lazy-start behavior
// without spawning real gopls processes.
type fakeClient struct {
	root   string
	closed atomic.Bool
}

func (f *fakeClient) Initialize(ctx context.Context) error { return nil }
func (f *fakeClient) Shutdown(ctx context.Context) error   { return nil }
func (f *fakeClient) Close(ctx context.Context) error      { f.closed.Store(true); return nil }
func (f *fakeClient) GoToDefinition(ctx context.Context, uri string, l, c int) ([]protocol.Location, error) {
	return nil, nil
}
func (f *fakeClient) FindReferences(ctx context.Context, uri string, l, c int, inc bool) ([]protocol.Location, error) {
	return nil, nil
}
func (f *fakeClient) GetDiagnostics(ctx context.Context, uri string) ([]protocol.Diagnostic, error) {
	return nil, nil
}
func (f *fakeClient) DidOpen(ctx context.Context, uri, lang, text string) error { return nil }
func (f *fakeClient) DidClose(ctx context.Context, uri string) error            { return nil }
func (f *fakeClient) GetHover(ctx context.Context, uri string, l, c int) (string, error) {
	return "", nil
}
func (f *fakeClient) GetCompletion(ctx context.Context, uri string, l, c int) ([]string, error) {
	return nil, nil
}
func (f *fakeClient) DocumentFormatting(ctx context.Context, uri string) ([]protocol.TextEdit, error) {
	return nil, nil
}
func (f *fakeClient) Rename(ctx context.Context, uri string, l, c int, n string) (*protocol.WorkspaceEdit, error) {
	return nil, nil
}
func (f *fakeClient) CodeActions(ctx context.Context, uri string, r protocol.Range) ([]protocol.CodeAction, error) {
	return nil, nil
}
func (f *fakeClient) WorkspaceSymbols(ctx context.Context, q string) ([]protocol.SymbolInformation, error) {
	return nil, nil
}
func (f *fakeClient) DocumentSymbols(ctx context.Context, uri string) ([]protocol.DocumentSymbol, error) {
	return nil, nil
}
func (f *fakeClient) NotifyDidChangeWatchedFiles(ctx context.Context, ch []protocol.FileEvent) error {
	return nil
}
func (f *fakeClient) OnDiagnostics(h client.DiagnosticsHandler) func() { return func() {} }

// countingFactory records how many times each root's factory is invoked, so
// tests can assert lazy start happens exactly once per module.
type countingFactory struct {
	mu    sync.Mutex
	calls map[string]int
}

func newCountingFactory() *countingFactory {
	return &countingFactory{calls: make(map[string]int)}
}

func (cf *countingFactory) factory() ClientFactory {
	return func(ctx context.Context, root string) (client.LSPClient, error) {
		cf.mu.Lock()
		cf.calls[root]++
		cf.mu.Unlock()
		return &fakeClient{root: root}, nil
	}
}

func (cf *countingFactory) count(root string) int {
	cf.mu.Lock()
	defer cf.mu.Unlock()
	return cf.calls[root]
}

// failingFactory returns an error for the given root, allowing tests to verify
// that one module's startup failure does not block others.
func failingFactory(failRoot string) ClientFactory {
	return func(ctx context.Context, root string) (client.LSPClient, error) {
		if root == failRoot {
			return nil, errors.New("boom: gopls refused to start")
		}
		return &fakeClient{root: root}, nil
	}
}

func newTestRegistry(t *testing.T, roots []string, factory ClientFactory) *Registry {
	t.Helper()
	reg, err := NewRegistry(roots, factory)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	return reg
}

func TestNewRegistry_RejectsEmptyRoots(t *testing.T) {
	if _, err := NewRegistry(nil, func(ctx context.Context, root string) (client.LSPClient, error) { return nil, nil }); err == nil {
		t.Fatal("expected error for no roots")
	}
}

func TestNewRegistry_RejectsNilFactory(t *testing.T) {
	if _, err := NewRegistry([]string{"/x"}, nil); err == nil {
		t.Fatal("expected error for nil factory")
	}
}

func TestNewRegistry_ParsesModuleName(t *testing.T) {
	dirA := t.TempDir()
	writeGoMod(t, dirA, "example.com/modA")

	reg := newTestRegistry(t, []string{dirA}, newCountingFactory().factory())
	overview := reg.Overview()
	if len(overview) != 1 || overview[0].Name != "example.com/modA" {
		t.Fatalf("expected module name example.com/modA, got %+v", overview)
	}
}

func TestNewRegistry_SortsByRootLengthDesc(t *testing.T) {
	short := t.TempDir()
	long := t.TempDir()
	reg := newTestRegistry(t, []string{short, long}, newCountingFactory().factory())
	all := reg.AllClients()
	if len(all) != 2 {
		t.Fatalf("expected 2 modules, got %d", len(all))
	}
	if len(all[0].Root) < len(all[1].Root) {
		t.Fatalf("expected longest root first, got %q then %q", all[0].Root, all[1].Root)
	}
}

func TestClientForURI_LazyStart(t *testing.T) {
	dirA := t.TempDir()
	writeGoMod(t, dirA, "modA")

	cf := newCountingFactory()
	reg := newTestRegistry(t, []string{dirA}, cf.factory())

	uri := "file://" + dirA + "/main.go"
	if cf.count(dirA) != 0 {
		t.Fatal("factory must not be called before first access")
	}

	c1, mod, err := reg.ClientForURI(context.Background(), uri)
	if err != nil {
		t.Fatalf("ClientForURI: %v", err)
	}
	if c1 == nil || mod == nil || !mod.Ready {
		t.Fatalf("expected started module, got client=%v ready=%v", c1, mod.Ready)
	}
	if cf.count(dirA) != 1 {
		t.Fatalf("expected 1 factory call, got %d", cf.count(dirA))
	}

	// Second access reuses the existing client, no new factory call.
	c2, _, err := reg.ClientForURI(context.Background(), uri)
	if err != nil {
		t.Fatalf("second ClientForURI: %v", err)
	}
	if c1 != c2 {
		t.Fatal("expected the same client instance on second access")
	}
	if cf.count(dirA) != 1 {
		t.Fatalf("expected still 1 factory call, got %d", cf.count(dirA))
	}
}

func TestClientForURI_NoMatchListsRoots(t *testing.T) {
	dirA := t.TempDir()
	writeGoMod(t, dirA, "modA")
	reg := newTestRegistry(t, []string{dirA}, newCountingFactory().factory())

	_, _, err := reg.ClientForURI(context.Background(), "file:///elsewhere/x.go")
	if err == nil {
		t.Fatal("expected error for unmatched URI")
	}
	if !strings.Contains(err.Error(), "no module found") {
		t.Fatalf("error should mention no module found: %s", err.Error())
	}
	if !strings.Contains(err.Error(), dirA) {
		t.Fatalf("error should list discovered root %q: %s", dirA, err.Error())
	}
}

func TestClientForURI_SingleModuleFailureDoesNotBlockOthers(t *testing.T) {
	dirA := t.TempDir()
	writeGoMod(t, dirA, "modA")
	dirB := t.TempDir()
	writeGoMod(t, dirB, "modB")

	reg := newTestRegistry(t, []string{dirA, dirB}, failingFactory(dirA))

	// modA fails to start.
	_, modA, err := reg.ClientForURI(context.Background(), "file://"+dirA+"/main.go")
	if err == nil {
		t.Fatal("expected modA startup to fail")
	}
	if modA == nil || modA.InitErr == "" {
		t.Fatalf("expected modA to record init error, got %+v", modA)
	}

	// modB still starts successfully despite modA's failure.
	cB, modB, err := reg.ClientForURI(context.Background(), "file://"+dirB+"/main.go")
	if err != nil {
		t.Fatalf("modB must not be blocked by modA failure: %v", err)
	}
	if cB == nil || !modB.Ready {
		t.Fatalf("expected modB ready, got %+v", modB)
	}

	// modA replays its recorded error without retrying the factory.
	_, _, err = reg.ClientForURI(context.Background(), "file://"+dirA+"/other.go")
	if err == nil {
		t.Fatal("expected modA to still fail on second access")
	}
}

func TestClientForURI_ConcurrentStartsOnce(t *testing.T) {
	dirA := t.TempDir()
	writeGoMod(t, dirA, "modA")
	cf := newCountingFactory()
	reg := newTestRegistry(t, []string{dirA}, cf.factory())

	uri := "file://" + dirA + "/main.go"
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := reg.ClientForURI(context.Background(), uri)
			if err != nil {
				t.Errorf("ClientForURI: %v", err)
			}
		}()
	}
	wg.Wait()

	if cf.count(dirA) != 1 {
		t.Fatalf("expected exactly 1 factory call under concurrency, got %d", cf.count(dirA))
	}
}

func TestOverview_ReflectsState(t *testing.T) {
	dirA := t.TempDir()
	writeGoMod(t, dirA, "modA")
	dirB := t.TempDir()
	writeGoMod(t, dirB, "modB")

	reg := newTestRegistry(t, []string{dirA, dirB}, failingFactory(dirA))

	// Trigger modA failure and modB success.
	_, _, _ = reg.ClientForURI(context.Background(), "file://"+dirA+"/main.go")
	_, _, _ = reg.ClientForURI(context.Background(), "file://"+dirB+"/main.go")

	overview := reg.Overview()
	if len(overview) != 2 {
		t.Fatalf("expected 2 modules in overview, got %d", len(overview))
	}
	byRoot := make(map[string]ModuleStatus, len(overview))
	for _, s := range overview {
		byRoot[s.Root] = s
	}
	if byRoot[dirA].Ready {
		t.Errorf("modA should not be ready: %+v", byRoot[dirA])
	}
	if byRoot[dirA].InitErr == "" {
		t.Errorf("modA should have init_err: %+v", byRoot[dirA])
	}
	if !byRoot[dirB].Ready {
		t.Errorf("modB should be ready: %+v", byRoot[dirB])
	}
}

func TestClose_StopsStartedClientsOnly(t *testing.T) {
	dirA := t.TempDir()
	writeGoMod(t, dirA, "modA")
	dirB := t.TempDir()
	writeGoMod(t, dirB, "modB")

	cf := newCountingFactory()
	reg := newTestRegistry(t, []string{dirA, dirB}, cf.factory())

	// Start only modA; modB is never accessed.
	_, _, err := reg.ClientForURI(context.Background(), "file://"+dirA+"/main.go")
	if err != nil {
		t.Fatal(err)
	}

	if err := reg.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}

	all := reg.AllClients()
	var startedA, startedB *fakeClient
	for _, m := range all {
		m.mu.Lock()
		cli := m.Client
		m.mu.Unlock()
		if fc, ok := cli.(*fakeClient); ok {
			if m.Root == dirA {
				startedA = fc
			} else {
				startedB = fc
			}
		}
	}
	if startedA == nil || !startedA.closed.Load() {
		t.Error("modA client should have been closed")
	}
	if startedB != nil {
		t.Error("modB should not have been started (nil client), got a fakeClient")
	}
}
