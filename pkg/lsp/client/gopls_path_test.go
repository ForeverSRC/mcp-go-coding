package client

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolveGoplsExecutableExplicitPath(t *testing.T) {
	dir := t.TempDir()
	fake := writeFakeGopls(t, dir)

	path, err := resolveGoplsExecutable(fake)
	if err != nil {
		t.Fatalf("resolveGoplsExecutable returned error: %v", err)
	}
	if path != fake {
		t.Fatalf("expected %q, got %q", fake, path)
	}
}

func TestResolveGoplsExecutablePathLookup(t *testing.T) {
	dir := t.TempDir()
	fake := writeFakeGopls(t, dir)

	t.Setenv("PATH", dir)
	t.Setenv("GOBIN", "")
	t.Setenv("GOPATH", "")

	path, err := resolveGoplsExecutable("")
	if err != nil {
		t.Fatalf("resolveGoplsExecutable returned error: %v", err)
	}
	if path != fake {
		t.Fatalf("expected %q, got %q", fake, path)
	}
}

func TestResolveGoplsExecutableGoBinFallback(t *testing.T) {
	dir := t.TempDir()
	fake := writeFakeGopls(t, dir)

	t.Setenv("PATH", "")
	t.Setenv("GOBIN", dir)
	t.Setenv("GOPATH", "")

	path, err := resolveGoplsExecutable("")
	if err != nil {
		t.Fatalf("resolveGoplsExecutable returned error: %v", err)
	}
	if path != fake {
		t.Fatalf("expected %q, got %q", fake, path)
	}
}

func TestResolveGoplsExecutableDefaultHomeFallback(t *testing.T) {
	dir := t.TempDir()
	goBin := filepath.Join(dir, "go", "bin")
	fake := writeFakeGopls(t, goBin)

	t.Setenv("PATH", "")
	t.Setenv("GOBIN", "")
	t.Setenv("GOPATH", "")
	t.Setenv("HOME", dir)

	path, err := resolveGoplsExecutable("")
	if err != nil {
		t.Fatalf("resolveGoplsExecutable returned error: %v", err)
	}
	if path != fake {
		t.Fatalf("expected %q, got %q", fake, path)
	}
}

func TestResolveGoplsExecutableNotFound(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("GOBIN", "")
	t.Setenv("GOPATH", "")
	t.Setenv("HOME", t.TempDir())

	if _, err := resolveGoplsExecutable(""); err == nil {
		t.Fatal("expected error when gopls is missing")
	}
}

func writeFakeGopls(t *testing.T, dir string) string {
	t.Helper()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}

	name := goplsBinaryName()
	path := filepath.Join(dir, name)
	content := []byte("#!/bin/sh\n")
	if runtime.GOOS == "windows" {
		content = []byte("@echo off\r\n")
	}

	if err := os.WriteFile(path, content, 0o755); err != nil {
		t.Fatalf("write fake gopls: %v", err)
	}

	return path
}

func TestResolveModuleRoot_FindsGoMod(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module modA\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "internal", "foo")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	dir, uri, err := resolveModuleRoot(sub)
	if err != nil {
		t.Fatalf("resolveModuleRoot: %v", err)
	}
	if dir != root {
		t.Fatalf("expected %q, got %q", root, dir)
	}
	if uri == "" {
		t.Fatal("expected non-empty URI")
	}
}

func TestResolveModuleRoot_IgnoresGoWork(t *testing.T) {
	// Meta root has a go.work but NO go.mod; a child module has go.mod.
	// resolveModuleRoot must NOT stop at the go.work meta root.
	meta := t.TempDir()
	if err := os.WriteFile(filepath.Join(meta, "go.work"), []byte("go 1.21\nuse ./modA\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	modA := filepath.Join(meta, "modA")
	if err := os.MkdirAll(modA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modA, "go.mod"), []byte("module modA\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dir, _, err := resolveModuleRoot(modA)
	if err != nil {
		t.Fatalf("resolveModuleRoot: %v", err)
	}
	if dir != modA {
		t.Fatalf("expected module root %q, got %q (go.work must not be absorbed)", modA, dir)
	}
}

func TestResolveModuleRoot_NoGoModError(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := resolveModuleRoot(dir); err == nil {
		t.Fatal("expected error when no go.mod found upward")
	}
}
