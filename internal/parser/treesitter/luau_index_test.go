//go:build cgo

package treesitter_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/indexer"
	"github.com/isink17/codegraph/internal/parser"
	"github.com/isink17/codegraph/internal/parser/treesitter"
	"github.com/isink17/codegraph/internal/store"
)

func TestLuauIndexUpdateNoopMatchesFresh(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	file := filepath.Join(root, "module.luau")
	write := func(src string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	paths := map[*store.Store]string{}
	open := func() (*store.Store, *indexer.Indexer) {
		t.Helper()
		dbPath := filepath.Join(t.TempDir(), "graph.db")
		s, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		paths[s] = dbPath
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
		return s, indexer.New(s, parser.NewRegistry(treesitter.NewLuau()), nil)
	}
	opt := indexer.Options{RepoRoot: root, NoHistory: true}
	write("export type Item = {count: number}\nlocal function old(x: number): number return x end\n")
	s, idx := open()
	if _, err := idx.Index(ctx, opt); err != nil {
		t.Fatal(err)
	}
	write("export type Item = {count: number}\nlocal function current(x: number): number\n x += 1\n return if x > 0 then x else 0\nend\nrequire(script.Parent.Shared)\n")
	if _, err := idx.Update(ctx, opt); err != nil {
		t.Fatal(err)
	}
	type graphState struct {
		Symbols    []graph.Symbol
		References []graph.Reference
	}
	snapshot := func(s *store.Store) graphState {
		t.Helper()
		repo, ok, err := s.PrimaryRepo(ctx)
		if err != nil || !ok {
			t.Fatalf("repo: %v %v", ok, err)
		}
		syms, edges, err := s.GraphSnapshot(ctx, repo.ID, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(edges) != 0 || len(syms) != 2 {
			t.Fatalf("unexpected graph: %+v %+v", syms, edges)
		}
		for i := range syms {
			syms[i].ID = 0
			syms[i].FileID = 0
		}
		// Compare persisted references too, excluding generated database IDs.
		db, err := sql.Open("sqlite", paths[s])
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		rows, err := db.QueryContext(ctx, `SELECT ref_kind, name, qualified_name, start_line, start_col, end_line, end_col FROM references_tbl ORDER BY start_line, start_col, ref_kind, name`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var refs []graph.Reference
		for rows.Next() {
			var r graph.Reference
			if err := rows.Scan(&r.Kind, &r.Name, &r.QualifiedName, &r.Range.StartLine, &r.Range.StartCol, &r.Range.EndLine, &r.Range.EndCol); err != nil {
				t.Fatal(err)
			}
			refs = append(refs, r)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if len(refs) != 2 {
			t.Fatalf("references = %+v", refs)
		}
		return graphState{Symbols: syms, References: refs}
	}
	updated := snapshot(s)
	if _, err := idx.Update(ctx, opt); err != nil {
		t.Fatal(err)
	}
	if got := snapshot(s); !reflect.DeepEqual(got, updated) {
		t.Fatalf("no-op changed graph: %+v / %+v", got, updated)
	}
	fresh, freshIdx := open()
	if _, err := freshIdx.Index(ctx, opt); err != nil {
		t.Fatal(err)
	}
	if got := snapshot(fresh); !reflect.DeepEqual(got, updated) {
		t.Fatalf("fresh/update mismatch: %+v / %+v", got, updated)
	}
}

func TestLuauUpgradeReparsesPreviouslyUnknownExtension(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "module.luau"), []byte("function ready() end\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	opt := indexer.Options{RepoRoot: root, NoHistory: true}
	if _, err := indexer.New(s, parser.NewRegistry(), nil).Index(ctx, opt); err != nil {
		t.Fatal(err)
	}
	idx := indexer.New(s, parser.NewRegistry(treesitter.NewLuau()), nil)
	if _, err := idx.Update(ctx, opt); err != nil {
		t.Fatal(err)
	}
	repo, ok, err := s.PrimaryRepo(ctx)
	if err != nil || !ok {
		t.Fatalf("repo = %v, %v", ok, err)
	}
	syms, _, err := s.GraphSnapshot(ctx, repo.ID, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(syms) != 1 || syms[0].QualifiedName != "ready" {
		t.Fatalf("upgrade symbols = %+v, want ready", syms)
	}
}
