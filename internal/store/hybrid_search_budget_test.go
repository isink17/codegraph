package store

import (
	"context"
	"strconv"
	"testing"

	"github.com/isink17/codegraph/internal/graph"
)

func TestHybridSearchMetadataStaysWithinSQLiteVariableBudget(t *testing.T) {
	ctx := context.Background()
	s, repoID := newQueryTestStore(t)
	symbols := make([]graph.Symbol, 1000)
	for i := range symbols {
		symbols[i] = graph.Symbol{
			Language: "go", Kind: "function", Name: "Duplicate", QualifiedName: "pkg.Duplicate",
			Signature: "()", StableKey: "stable-" + formatTestIndex(i),
			Range: graph.Position{StartLine: i + 1, EndLine: i + 2},
		}
	}
	ids, err := s.ReplaceFileGraphsBatchWithSymbolIDs(ctx, repoID, 1, []ReplaceFileGraphInput{{
		Path: "same.go", Language: "go", ContentHash: "same",
		Parsed: graph.ParsedFile{Language: "go", Symbols: symbols},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	embeddings := make([]SymbolEmbeddingUpsert, len(symbols))
	for i, id := range ids.SymbolIDs[0] {
		embeddings[i] = SymbolEmbeddingUpsert{SymbolID: id, FileID: ids.FileIDs[0], Vector: []float32{1, 0}}
	}
	if err := s.UpsertSymbolEmbeddings(ctx, repoID, "test", embeddings); err != nil {
		t.Fatal(err)
	}

	guard := newBudgetQuerier(s.db)
	readCtx := context.WithValue(ctx, parserSemanticGraphQueryerKey{}, guard)
	rows, err := s.HybridSearch(readCtx, repoID, "pkg.Duplicate", []float32{1, 0}, 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 500 {
		t.Fatalf("HybridSearch rows = %d, want 500", len(rows))
	}
	metadata := guard.matching("SELECT id, stable_key, start_line, start_col, end_line, end_col FROM symbols", "repo_id = ? AND id IN")
	if len(metadata) < 2 {
		t.Fatalf("metadata statements = %d, want batching across the variable boundary", len(metadata))
	}
	if guard.maxArgs > sqliteDefaultMaxVariables {
		t.Fatalf("maximum bound arguments = %d, want <= %d", guard.maxArgs, sqliteDefaultMaxVariables)
	}
}

func formatTestIndex(i int) string {
	return strconv.Itoa(i)
}
