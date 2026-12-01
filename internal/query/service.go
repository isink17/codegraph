package query

import (
	"context"
	"sort"

	"github.com/isink17/codegraph/internal/embedding"
	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/store"
)

type Service struct {
	store    *store.Store
	embedder embedding.Embedder
	// ctxStore is the store surface ContextForTask expands the graph through. It
	// always points at store, and exists so a test can count the round trips a
	// context request makes: fixing seed parsing woke up caller/callee expansion
	// that had been dormant, and the guard is what keeps it from silently
	// regressing into a query storm.
	ctxStore contextStoreOps
}

func New(s *store.Store, embedder embedding.Embedder) *Service {
	if embedder == nil {
		embedder = embedding.NewNoop()
	}
	return &Service{store: s, embedder: embedder, ctxStore: s}
}

// requirePaths is the Service-owned path-format gate. Every exported method
// that reads, derives, exports or summarises indexed repository data calls it
// before touching the store, so a pre-P23 index fails closed with
// store.ErrRepositoryPathFormatRebuild no matter which surface (CLI, MCP,
// export, another package) invoked the method.
func (s *Service) requirePaths(ctx context.Context, repoID int64) error {
	return s.store.RequireCanonicalRepositoryPaths(ctx, repoID)
}

func (s *Service) Stats(ctx context.Context, repoID int64) (graph.Stats, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return graph.Stats{}, err
	}
	return s.store.Stats(ctx, repoID)
}

func (s *Service) ArchitectureOverview(ctx context.Context, repoID int64) (map[string]any, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.ArchitectureOverview(ctx, repoID)
}

func (s *Service) FindSymbol(ctx context.Context, repoID int64, query string, limit, offset int) ([]graph.Symbol, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.FindSymbol(ctx, repoID, query, limit, offset)
}

func (s *Service) FindSymbolExact(ctx context.Context, repoID int64, query string, limit, offset int) ([]graph.Symbol, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.FindSymbolExact(ctx, repoID, query, limit, offset)
}

func (s *Service) FindSymbolExactResult(ctx context.Context, repoID int64, query string, limit, offset int) (store.SymbolSearchResult, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return store.SymbolSearchResult{}, err
	}
	return s.store.FindSymbolExactResult(ctx, repoID, query, limit, offset)
}

func (s *Service) SearchSymbols(ctx context.Context, repoID int64, query string, limit, offset int) ([]graph.Symbol, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.SearchSymbols(ctx, repoID, query, limit, offset)
}

func (s *Service) SearchSymbolsResult(ctx context.Context, repoID int64, query string, limit, offset int) (store.SymbolSearchResult, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return store.SymbolSearchResult{}, err
	}
	return s.store.SearchSymbolsResult(ctx, repoID, query, limit, offset)
}

func (s *Service) FindSymbolPreferredResult(ctx context.Context, repoID int64, query string, limit, offset int) (store.SymbolSearchResult, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return store.SymbolSearchResult{}, err
	}
	return s.store.FindSymbolPreferredResult(ctx, repoID, query, limit, offset)
}

func (s *Service) FindCallers(ctx context.Context, repoID int64, symbol string, symbolID int64, limit, offset int) ([]graph.Symbol, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.FindCallers(ctx, repoID, symbol, symbolID, limit, offset)
}

func (s *Service) FindCallersResult(ctx context.Context, repoID int64, symbol string, symbolID int64, limit, offset int) (store.NeighborResult, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return store.NeighborResult{}, err
	}
	return s.store.FindCallersResult(ctx, repoID, symbol, symbolID, limit, offset)
}

func (s *Service) FindCallees(ctx context.Context, repoID int64, symbol string, symbolID int64, limit, offset int) ([]graph.Symbol, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.FindCallees(ctx, repoID, symbol, symbolID, limit, offset)
}

func (s *Service) FindCalleesResult(ctx context.Context, repoID int64, symbol string, symbolID int64, limit, offset int) (store.NeighborResult, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return store.NeighborResult{}, err
	}
	return s.store.FindCalleesResult(ctx, repoID, symbol, symbolID, limit, offset)
}

func (s *Service) ImpactRadius(ctx context.Context, repoID int64, symbols []string, files []string, depth, limit, offset int) (map[string]any, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.ImpactRadius(ctx, repoID, symbols, files, depth, limit, offset)
}

func (s *Service) RelatedTests(ctx context.Context, repoID int64, symbol, file string, limit, offset int) ([]store.RelatedTest, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.RelatedTests(ctx, repoID, symbol, file, limit, offset)
}

func (s *Service) RelatedTestsResult(ctx context.Context, repoID int64, symbol, file string, limit, offset int) (store.RelatedTestsResult, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return store.RelatedTestsResult{}, err
	}
	return s.store.RelatedTestsResult(ctx, repoID, symbol, file, limit, offset)
}

func (s *Service) RelatedTestsForFilesResult(ctx context.Context, repoID int64, files []string, limit, offset int) (store.RelatedTestsForFilesResult, error) {
	tests, err := s.RelatedTestsForFiles(ctx, repoID, files, limit, offset)
	if err != nil {
		return store.RelatedTestsForFilesResult{}, err
	}
	present, err := s.store.RelatedTestFilesPresent(ctx, repoID, files)
	if err != nil {
		return store.RelatedTestsForFilesResult{}, err
	}
	result := store.RelatedTestsForFilesResult{Requested: len(files), Tests: tests}
	for i, found := range present {
		if found {
			result.Found++
		} else {
			result.Missing = append(result.Missing, files[i])
		}
	}
	return result, nil
}

func (s *Service) RelatedTestsForFiles(ctx context.Context, repoID int64, files []string, limit, offset int) ([]store.RelatedTest, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 20
	}
	perFileLimit := min(max(50, limit+offset), 1000)
	perFile, err := s.store.RelatedTestsForFiles(ctx, repoID, files, perFileLimit, 0)
	if err != nil {
		return nil, err
	}

	// One row per (file, symbol), holding the strongest evidence any seed file
	// produced, so reason and score do not depend on the order files are given.
	type testKey struct{ file, symbol string }
	best := map[testKey]int{}
	var all []store.RelatedTest
	for _, tests := range perFile {
		for _, t := range tests {
			key := testKey{t.File, t.Symbol}
			if i, ok := best[key]; !ok {
				best[key] = len(all)
				all = append(all, t)
			} else if store.StrongerRelatedTest(t, all[i]) {
				all[i] = t
			}
		}
	}
	// Sort deterministically: score desc, then file, then symbol.
	sort.Slice(all, func(i, j int) bool {
		if all[i].Score != all[j].Score {
			return all[i].Score > all[j].Score
		}
		if all[i].File != all[j].File {
			return all[i].File < all[j].File
		}
		return all[i].Symbol < all[j].Symbol
	})
	// Apply limit/offset.
	if offset >= len(all) {
		return []store.RelatedTest{}, nil
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	return all[offset:end], nil
}

// SemanticSearch performs hybrid search (vector + FTS) when embeddings are
// available, falling back to token-overlap search otherwise.
func (s *Service) SemanticSearch(ctx context.Context, repoID int64, query string, limit, offset int) ([]map[string]any, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.semanticSearch(ctx, repoID, query, limit, offset)
}

// semanticSearch is SemanticSearch after the path-format gate, for callers
// that have already passed it (ContextForTask).
func (s *Service) semanticSearch(ctx context.Context, repoID int64, query string, limit, offset int) ([]map[string]any, error) {
	if !embedding.IsNoop(s.embedder) {
		hasEmb, _ := s.store.HasEmbeddings(ctx, repoID)
		if hasEmb {
			queryVec, err := s.embedder.Embed(ctx, query)
			if err == nil && queryVec != nil {
				return s.store.HybridSearch(ctx, repoID, query, queryVec, limit, offset)
			}
			// Fall through to token-overlap on embedding error.
		}
	}
	return s.store.SemanticSearch(ctx, repoID, query, limit, offset)
}

func (s *Service) FindDeadCodeResult(ctx context.Context, repoID int64, limit, offset int) (store.DeadCodeResult, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return store.DeadCodeResult{}, err
	}
	return s.store.FindDeadCodeResult(ctx, repoID, limit, offset)
}

func (s *Service) ListFiles(ctx context.Context, repoID int64, pathFilter string, limit, offset int) ([]map[string]any, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.ListFiles(ctx, repoID, pathFilter, limit, offset)
}

func (s *Service) GraphSnapshot(ctx context.Context, repoID int64, symbol string, depth int) ([]graph.Symbol, []store.ExportEdge, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, nil, err
	}
	return s.store.GraphSnapshot(ctx, repoID, symbol, depth)
}

func (s *Service) ExportSymbolsPage(ctx context.Context, repoID int64, limit, offset int) ([]graph.Symbol, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.ExportSymbolsPage(ctx, repoID, limit, offset)
}

func (s *Service) ExportEdgesPage(ctx context.Context, repoID int64, limit, offset int) ([]store.ExportEdge, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.ExportEdgesPage(ctx, repoID, limit, offset)
}

func (s *Service) ExportDOTNodeNamesPage(ctx context.Context, repoID int64, limit, offset int) ([]string, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.ExportDOTNodeNamesPage(ctx, repoID, limit, offset)
}

func (s *Service) TraceDependencies(ctx context.Context, repoID int64, symbol string, direction string, maxDepth, limit, offset int) ([]map[string]any, int, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, 0, err
	}
	return s.store.TraceDependencies(ctx, repoID, symbol, direction, maxDepth, limit, offset)
}

func (s *Service) TraceDependenciesResult(ctx context.Context, repoID int64, symbol, direction string, maxDepth, limit, offset int) (store.TraceResult, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return store.TraceResult{}, err
	}
	return s.store.TraceDependenciesResult(ctx, repoID, symbol, direction, maxDepth, limit, offset)
}

func (s *Service) BenchmarkTokens(ctx context.Context, repoID int64, task string) (map[string]any, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.BenchmarkTokens(ctx, repoID, task)
}

func (s *Service) ResolveCrossLanguageLinks(ctx context.Context, repoID int64) (int, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return 0, err
	}
	return s.store.ResolveCrossLanguageLinks(ctx, repoID)
}

func (s *Service) PageRank(ctx context.Context, repoID int64, limit int) ([]map[string]any, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.PageRank(ctx, repoID, limit)
}

func (s *Service) CouplingMetrics(ctx context.Context, repoID int64, limit int) ([]map[string]any, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.CouplingMetrics(ctx, repoID, limit)
}

func (s *Service) DetectCycles(ctx context.Context, repoID int64, limit int) ([]map[string]any, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.DetectCycles(ctx, repoID, limit)
}

func (s *Service) AllImports(ctx context.Context, repoID int64) (map[string][]string, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.AllImports(ctx, repoID)
}

func (s *Service) AllFilePaths(ctx context.Context, repoID int64) ([]string, error) {
	if err := s.requirePaths(ctx, repoID); err != nil {
		return nil, err
	}
	return s.store.AllFilePaths(ctx, repoID)
}
