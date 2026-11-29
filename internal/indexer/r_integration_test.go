//go:build cgo

package indexer

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/isink17/codegraph/internal/parser"
	"github.com/isink17/codegraph/internal/parser/treesitter"
	"github.com/isink17/codegraph/internal/store"
)

func TestRFreshIncrementalParity(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	path := filepath.Join(root, "main.R")
	source := []byte("helper <- function(x) x + 1\nrun <- function() helper(1)\n")
	if err := os.WriteFile(path, source, 0o600); err != nil {
		t.Fatal(err)
	}
	open := func(dbPath string) (*store.Store, int64, *Indexer) {
		s, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		repo, err := s.UpsertRepo(ctx, root)
		if err != nil {
			s.Close()
			t.Fatal(err)
		}
		return s, repo.ID, New(s, parser.NewRegistry(treesitter.NewR()), nil)
	}
	inc, incRepo, incIdx := open(filepath.Join(t.TempDir(), "inc.sqlite"))
	defer inc.Close()
	if _, err := incIdx.Index(ctx, Options{RepoRoot: root}); err != nil {
		t.Fatal(err)
	}
	before, err := inc.SemanticGraph(ctx, incRepo)
	if err != nil {
		t.Fatal(err)
	}
	updated := []byte("helper <- function(x) x + 2\nrun <- function() helper(2)\nnew_fn <- function() run()\n")
	if err := os.WriteFile(path, updated, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := incIdx.Update(ctx, Options{RepoRoot: root}); err != nil {
		t.Fatal(err)
	}
	after, err := inc.SemanticGraph(ctx, incRepo)
	if err != nil {
		t.Fatal(err)
	}
	fresh, freshRepo, freshIdx := open(filepath.Join(t.TempDir(), "fresh.sqlite"))
	defer fresh.Close()
	if _, err := freshIdx.Index(ctx, Options{RepoRoot: root}); err != nil {
		t.Fatal(err)
	}
	want, err := fresh.SemanticGraph(ctx, freshRepo)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after, want) {
		t.Fatalf("R incremental graph differs from fresh")
	}
	if reflect.DeepEqual(before, after) {
		t.Fatalf("R update did not change graph")
	}
}
