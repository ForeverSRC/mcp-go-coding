package fs_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ForeverSRC/mcp-go-coding/pkg/fs"
)

// TestMultiWatcher_RoutesToEachModuleNotifier starts a MultiWatcher over two
// module dirs and verifies that a file change under each root reaches that
// module's notifier only.
func TestMultiWatcher_RoutesToEachModuleNotifier(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	notifierA := newStubNotifier()
	notifierB := newStubNotifier()

	mw := fs.NewMultiWatcher([]fs.ModuleWatch{
		{Root: dirA, Notifier: notifierA},
		{Root: dirB, Notifier: notifierB},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mw.Run(ctx)
	// Let inotify watches settle.
	time.Sleep(100 * time.Millisecond)

	if err := os.WriteFile(filepath.Join(dirA, "a.go"), []byte("package a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "b.go"), []byte("package b"), 0o644); err != nil {
		t.Fatal(err)
	}

	notifierA.waitForNotification(t, 2*time.Second)
	notifierB.waitForNotification(t, 2*time.Second)

	gotA := notifierA.allChanges()
	if len(gotA) != 1 || !strings.HasSuffix(gotA[0].URI, "/a.go") {
		t.Fatalf("expected one a.go event in A, got %+v", gotA)
	}
	gotB := notifierB.allChanges()
	if len(gotB) != 1 || !strings.HasSuffix(gotB[0].URI, "/b.go") {
		t.Fatalf("expected one b.go event in B, got %+v", gotB)
	}
}

func TestMultiWatcher_NoModulesIsNoop(t *testing.T) {
	mw := fs.NewMultiWatcher(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	mw.Run(ctx) // must not block or panic
}
