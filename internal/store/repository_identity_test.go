package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
