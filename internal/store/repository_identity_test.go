package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestUpsertRepoRefusesCurrentAndHistoricalDuplicateRows(t *testing.T) {
	root := t.TempDir()
	s, err := Open(filepath.Join(t.TempDir(), "repo.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical, err := CanonicalRepoPath(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertRepo(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO repos(root_path, canonical_path, created_at, updated_at) VALUES(?, ?, '', '')`, root, canonical+"/../"+filepath.Base(canonical)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertRepo(context.Background(), root); err == nil {
		t.Fatal("UpsertRepo accepted duplicate physical repository rows")
	}
}

func TestCanonicalRepoPathIgnoresEarlierSymlinkAlias(t *testing.T) {
	parent := t.TempDir()
	realRoot := filepath.Join(parent, "real")
	if err := os.Mkdir(realRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	before, err := CanonicalRepoPath(realRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realRoot, filepath.Join(parent, "0-alias")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	after, err := CanonicalRepoPath(realRoot)
	if err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatalf("canonical path changed after unrelated symlink: before %q after %q", before, after)
	}
}

func TestCanonicalRepoPathPreservesAccessibleRepositorySpelling(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Repos", "CodeGraph")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := CanonicalRepoPath(root)
	if err != nil {
		eval, evalErr := filepath.EvalSymlinks(root)
		t.Fatalf("CanonicalRepoPath(root=%q temp=%q eval=%q evalErr=%v): %v", root, os.TempDir(), eval, evalErr, err)
	}
	if got != root {
		t.Fatalf("CanonicalRepoPath(%q) = %q, want on-disk spelling %q", root, got, root)
	}
	missing := filepath.Join(root, "not-created-yet")
	got, err = CanonicalRepoPath(missing)
	if err != nil || got != missing {
		t.Fatalf("CanonicalRepoPath(missing %q) = %q, %v", missing, got, err)
	}
}

func TestCanonicalRepoPathResolvesWindowsJunctionAlias(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junction identity is Windows-specific")
	}
	parent := t.TempDir()
	target := filepath.Join(parent, "Target")
	alias := filepath.Join(parent, "Alias")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, alias); err != nil {
		t.Skipf("directory symlink or junction unavailable: %v", err)
	}
	want, err := CanonicalRepoPath(target)
	if err != nil {
		t.Fatal(err)
	}
	got, err := CanonicalRepoPath(alias)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("CanonicalRepoPath(alias %q) = %q, want target identity %q", alias, got, want)
	}
}

func BenchmarkCanonicalRepoPathDeepDirectory(b *testing.B) {
	root := b.TempDir()
	path := root
	for i := 0; i < 8; i++ {
		path = filepath.Join(path, "component")
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 256; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("entry-%03d", i)), nil, 0o600); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := CanonicalRepoPath(path); err != nil {
			b.Fatal(err)
		}
	}
}
