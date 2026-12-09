package store_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/store"
)

func testSymbol(index int) *int { return &index }

func persistCollisionFixture(t *testing.T, symbols []graph.Symbol, links []graph.TestLink) []store.TestLinkRow {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "graph.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	repo, err := s.UpsertRepo(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.ReplaceFileGraphsBatch(ctx, repo.ID, 1, []store.ReplaceFileGraphInput{{
		Path: "identity_test.go", Language: "go", ContentHash: "identity",
		Parsed: graph.ParsedFile{Language: "go", Symbols: symbols, TestLinks: links},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.TestLinksForTest(ctx, repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func collisionSymbols() []graph.Symbol {
	return []graph.Symbol{
		{Language: "go", Kind: "function", Name: "TestA", QualifiedName: "pkg.TestA", StableKey: "same", Range: graph.Position{StartLine: 1, EndLine: 3}},
		{Language: "go", Kind: "function", Name: "TestB", QualifiedName: "pkg.TestB", StableKey: "same", Range: graph.Position{StartLine: 5, EndLine: 7}},
	}
}

func collisionLinks(order []int) []graph.TestLink {
	links := make([]graph.TestLink, 0, len(order))
	for _, index := range order {
		name := "A"
		if index == 1 {
			name = "B"
		}
		links = append(links, graph.TestLink{
			TestName: name, TestSymbolKey: "same", TestSymbolIndex: testSymbol(index),
			TargetStableKey: "target-" + name, Reason: "test_name_match",
		})
	}
	return links
}

func TestPersistedTestSymbolIdentitySurvivesStableKeyCollision(t *testing.T) {
	rows := persistCollisionFixture(t, collisionSymbols(), collisionLinks([]int{0, 1}))
	owners := map[string]string{}
	for _, row := range rows {
		owners[row.TargetStableKey] = row.TestSymbolName
	}
	if len(rows) != 2 || owners["target-A"] != "TestA" || owners["target-B"] != "TestB" {
		t.Fatalf("test link ownership = %+v, want target-A->TestA and target-B->TestB", rows)
	}
	if rows[0].TestSymbolID == nil || rows[1].TestSymbolID == nil || *rows[0].TestSymbolID == *rows[1].TestSymbolID {
		t.Fatalf("test link IDs = %+v, want two distinct persisted IDs", rows)
	}
}

func TestSymbolEmbeddingIdentitySurvivesStableKeyCollision(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "graph.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	repo, err := s.UpsertRepo(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.ReplaceFileGraphsBatchWithSymbolIDs(ctx, repo.ID, 1, []store.ReplaceFileGraphInput{{
		Path: "symbols.go", Language: "go", ContentHash: "embedding-identity",
		Parsed: graph.ParsedFile{Language: "go", Symbols: []graph.Symbol{
			{Language: "go", Kind: "function", Name: "A", QualifiedName: "pkg.A", StableKey: "same", Range: graph.Position{StartLine: 1, EndLine: 2}},
			{Language: "go", Kind: "function", Name: "B", QualifiedName: "pkg.B", StableKey: "same", Range: graph.Position{StartLine: 4, EndLine: 5}},
		}},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.SymbolIDs) != 1 || len(result.SymbolIDs[0]) != 2 || result.SymbolIDs[0][0] == result.SymbolIDs[0][1] {
		t.Fatalf("persisted symbol IDs = %+v", result.SymbolIDs)
	}
	if err := s.UpsertSymbolEmbeddings(ctx, repo.ID, "test", []store.SymbolEmbeddingUpsert{
		{SymbolID: result.SymbolIDs[0][1], FileID: result.FileIDs[0], Vector: []float32{0, 1}},
		{SymbolID: result.SymbolIDs[0][0], FileID: result.FileIDs[0], Vector: []float32{1, 0}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query []float32
		want  string
	}{{[]float32{1, 0}, "pkg.A"}, {[]float32{0, 1}, "pkg.B"}} {
		rows, err := s.VectorSearch(ctx, repo.ID, tc.query, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0]["symbol"] != tc.want {
			t.Fatalf("VectorSearch(%v) = %+v, want %s", tc.query, rows, tc.want)
		}
	}
}

func TestHybridSearchTieBreakUsesSemanticIdentity(t *testing.T) {
	ctx := context.Background()
	build := func(t *testing.T, order []graph.Symbol) (*store.Store, int64, map[int64]string) {
		t.Helper()
		s, err := store.Open(filepath.Join(t.TempDir(), "graph.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		repo, err := s.UpsertRepo(ctx, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ids, err := s.ReplaceFileGraphsBatchWithSymbolIDs(ctx, repo.ID, 1, []store.ReplaceFileGraphInput{{Path: "same.go", Language: "go", ContentHash: "same", Parsed: graph.ParsedFile{Language: "go", Symbols: order}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertSymbolEmbeddings(ctx, repo.ID, "test", []store.SymbolEmbeddingUpsert{{SymbolID: ids.SymbolIDs[0][0], FileID: ids.FileIDs[0], Vector: []float32{1, 0}}, {SymbolID: ids.SymbolIDs[0][1], FileID: ids.FileIDs[0], Vector: []float32{1, 0}}}); err != nil {
			t.Fatal(err)
		}
		rows, err := s.ExportSymbolsPage(ctx, repo.ID, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		keys := make(map[int64]string, len(rows))
		for _, row := range rows {
			keys[row.ID] = row.StableKey
		}
		return s, repo.ID, keys
	}
	s1, repo1, keys1 := build(t, []graph.Symbol{
		{Language: "go", Kind: "function", Name: "Duplicate", QualifiedName: "pkg.Duplicate", Signature: "()", StableKey: "stable-b", Range: graph.Position{StartLine: 20, EndLine: 22}},
		{Language: "go", Kind: "function", Name: "Duplicate", QualifiedName: "pkg.Duplicate", Signature: "()", StableKey: "stable-a", Range: graph.Position{StartLine: 30, EndLine: 32}},
	})
	defer s1.Close()
	s2, repo2, keys2 := build(t, []graph.Symbol{
		{Language: "go", Kind: "function", Name: "Duplicate", QualifiedName: "pkg.Duplicate", Signature: "()", StableKey: "stable-a", Range: graph.Position{StartLine: 30, EndLine: 32}},
		{Language: "go", Kind: "function", Name: "Duplicate", QualifiedName: "pkg.Duplicate", Signature: "()", StableKey: "stable-b", Range: graph.Position{StartLine: 20, EndLine: 22}},
	})
	defer s2.Close()
	for name, tc := range map[string]struct {
		s    *store.Store
		repo int64
		keys map[int64]string
	}{
		"first insertion order":    {s: s1, repo: repo1, keys: keys1},
		"reversed insertion order": {s: s2, repo: repo2, keys: keys2},
	} {
		rows, err := tc.s.HybridSearch(ctx, tc.repo, "Duplicate", []float32{1, 0}, 2, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 || rows[0]["score"] != rows[1]["score"] {
			t.Fatalf("%s rows = %+v, want two equal-score candidates", name, rows)
		}
		if got := []string{tc.keys[rows[0]["symbol_id"].(int64)], tc.keys[rows[1]["symbol_id"].(int64)]}; !slices.Equal(got, []string{"stable-a", "stable-b"}) {
			t.Fatalf("%s full order = %v, want stable identity order", name, got)
		}
		for offset, want := range []string{"stable-a", "stable-b"} {
			page := mustHybridSearch(t, tc.s, tc.repo, ctx, 1, offset)
			if got := tc.keys[page[0]["symbol_id"].(int64)]; got != want {
				t.Fatalf("%s page offset %d = %s, want %s", name, offset, got, want)
			}
		}
	}
}

func mustHybridSearch(t *testing.T, s *store.Store, repo int64, ctx context.Context, limit, offset int) []map[string]any {
	t.Helper()
	rows, err := s.HybridSearch(ctx, repo, "Duplicate", []float32{1, 0}, limit, offset)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("HybridSearch(%d, %d) = %+v, want one row", limit, offset, rows)
	}
	return rows
}

func TestPersistedTestSymbolIdentityMissingReferenceFailsClosed(t *testing.T) {
	rows := persistCollisionFixture(t, collisionSymbols(), []graph.TestLink{{
		TestName: "A", TestSymbolKey: "same", TargetStableKey: "target-A", Reason: "test_name_match",
	}})
	if len(rows) != 1 || rows[0].TestSymbolID != nil {
		t.Fatalf("missing exact reference = %+v, want NULL test_symbol_id", rows)
	}
	rows = persistCollisionFixture(t, collisionSymbols(), []graph.TestLink{{
		TestName: "A", TestSymbolKey: "same", TestSymbolIndex: testSymbol(2), TargetStableKey: "target-A", Reason: "test_name_match",
	}})
	if len(rows) != 1 || rows[0].TestSymbolID != nil {
		t.Fatalf("invalid exact reference = %+v, want NULL test_symbol_id", rows)
	}
}

func TestPersistedTestSymbolIdentityFollowsReversedEmission(t *testing.T) {
	rows := persistCollisionFixture(t, collisionSymbols(), collisionLinks([]int{1, 0}))
	owners := map[string]string{}
	for _, row := range rows {
		owners[row.TargetStableKey] = row.TestSymbolName
	}
	if owners["target-A"] != "TestA" || owners["target-B"] != "TestB" {
		t.Fatalf("reversed emission ownership = %+v, want target-A->TestA and target-B->TestB", rows)
	}
}

func TestPersistedTestSymbolIdentityRejectsNonTestReference(t *testing.T) {
	symbols := append(collisionSymbols(), graph.Symbol{Language: "go", Kind: "type", Name: "NotATest", StableKey: "other"})
	rows := persistCollisionFixture(t, symbols, []graph.TestLink{{
		TestName: "A", TestSymbolKey: "other", TestSymbolIndex: testSymbol(2), TargetStableKey: "target-A", Reason: "test_name_match",
	}})
	if len(rows) != 1 || rows[0].TestSymbolID != nil {
		t.Fatalf("non-test reference = %+v, want NULL test_symbol_id", rows)
	}
}

func TestRelatedTestsUsesExactPersistedTestSymbolIdentity(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	s, err := store.Open(filepath.Join(t.TempDir(), "graph.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	repo, err := s.UpsertRepo(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureCanonicalRepositoryPaths(ctx, repo.ID, true); err != nil {
		t.Fatal(err)
	}
	targets := graph.ParsedFile{Language: "go", Symbols: []graph.Symbol{
		{Language: "go", Kind: "function", Name: "TargetA", QualifiedName: "pkg.TargetA", StableKey: "func:pkg::TargetA", Range: graph.Position{StartLine: 1, EndLine: 3}},
		{Language: "go", Kind: "function", Name: "TargetB", QualifiedName: "pkg.TargetB", StableKey: "func:pkg::TargetB", Range: graph.Position{StartLine: 5, EndLine: 7}},
	}}
	tests := graph.ParsedFile{Language: "go", Symbols: collisionSymbols(),
		Edges: []graph.Edge{
			{DstName: "pkg.TargetA", Kind: "calls", Evidence: "A", Line: 2},
			{DstName: "pkg.TargetB", Kind: "calls", Evidence: "B", Line: 6},
		}, TestLinks: []graph.TestLink{
			{TestName: "A", TestSymbolKey: "same", TestSymbolIndex: testSymbol(0), TargetStableKey: "func:pkg::TargetA", Reason: "test_name_match"},
			{TestName: "B", TestSymbolKey: "same", TestSymbolIndex: testSymbol(1), TargetStableKey: "func:pkg::TargetB", Reason: "test_name_match"},
		}}
	_, err = s.ReplaceFileGraphsBatch(ctx, repo.ID, 1, []store.ReplaceFileGraphInput{
		{Path: "targets.go", Language: "go", ContentHash: "targets", Parsed: targets},
		{Path: "identity_test.go", Language: "go", ContentHash: "tests", Parsed: tests},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveEdges(ctx, repo.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveTestLinks(ctx, repo.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ target, want string }{{"pkg.TargetA", "pkg.TestA"}, {"pkg.TargetB", "pkg.TestB"}} {
		got, err := s.RelatedTests(ctx, repo.ID, tc.target, "", 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Symbol != tc.want {
			t.Fatalf("RelatedTests(%q) = %+v, want only %s", tc.target, got, tc.want)
		}
	}
	// Replace the test file: TestA disappears and TestB is recreated at the
	// first parser position. The new row must not inherit TestA's identity.
	recreated := graph.ParsedFile{Language: "go", Symbols: []graph.Symbol{collisionSymbols()[1]}, TestLinks: []graph.TestLink{{
		TestName: "B", TestSymbolKey: "same", TestSymbolIndex: testSymbol(0),
		TargetStableKey: "func:pkg::TargetB", Reason: "test_name_match",
	}}}
	_, err = s.ReplaceFileGraphsBatch(ctx, repo.ID, 2, []store.ReplaceFileGraphInput{{
		Path: "identity_test.go", Language: "go", ContentHash: "recreated", Parsed: recreated,
	}})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.TestLinksForTest(ctx, repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].TestSymbolName != "TestB" || rows[0].TestSymbolID == nil {
		t.Fatalf("recreated test link = %+v, want live TestB identity", rows)
	}
	fresh := persistCollisionFixture(t, []graph.Symbol{collisionSymbols()[1]}, recreated.TestLinks)
	if len(fresh) != 1 || fresh[0].TargetStableKey != rows[0].TargetStableKey || fresh[0].TestSymbolName != rows[0].TestSymbolName {
		t.Fatalf("incremental/fresh semantic identity diverged: recreated=%+v fresh=%+v", rows, fresh)
	}
}
