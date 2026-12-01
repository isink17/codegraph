package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/platform"
)

type ImpactSeedPresence struct {
	Requested int      `json:"requested"`
	Found     int      `json:"found"`
	Missing   []string `json:"missing"`
}

func (s *Store) SearchSymbolsResult(ctx context.Context, repoID int64, query string, limit, offset int) (SymbolSearchResult, error) {
	return s.searchSymbolsWithPresence(ctx, repoID, query, limit, offset, false)
}

// FindSymbolPreferredResult prefers literal qualified identities, retaining all
// exact candidates and falling back to search only when that identity is absent.
func (s *Store) FindSymbolPreferredResult(ctx context.Context, repoID int64, query string, limit, offset int) (SymbolSearchResult, error) {
	return s.searchSymbolsWithPresence(ctx, repoID, query, limit, offset, true)
}

// searchSymbolsWithPresence evaluates the candidate CTE once. The metadata
// row keeps presence available even when the requested page is empty.
func (s *Store) searchSymbolsWithPresence(ctx context.Context, repoID int64, query string, limit, offset int, preferQualified bool) (SymbolSearchResult, error) {
	var exactCTE string
	if preferQualified {
		exactCTE = `exact_matches AS MATERIALIZED (
			SELECT s.id FROM symbols s
			JOIN files f ON f.id = s.file_id AND f.repo_id = s.repo_id AND f.is_deleted = 0
			WHERE s.repo_id = ? AND s.qualified_name = ?
		), `
	}
	search := func(candidates string, args ...any) (SymbolSearchResult, error) {
		if preferQualified {
			// Choose the tier before pagination, in the same snapshot as presence
			// and rows. An exhausted exact page must not become a fuzzy page.
			candidates = `SELECT id FROM exact_matches UNION ALL ` + candidates + ` AND NOT EXISTS (SELECT 1 FROM exact_matches)`
			args = append([]any{repoID, query}, args...)
		}
		args = append(args, safeLimit(limit), safeOffset(offset))
		rows, err := s.parserSemanticQueryer(ctx).QueryContext(ctx, `
		WITH `+exactCTE+`matches AS MATERIALIZED (`+candidates+`), page AS (
			SELECT matches.id FROM matches
			JOIN symbols s ON s.id = matches.id
			JOIN files f ON f.id = s.file_id AND f.is_deleted = 0
			ORDER BY f.path ASC, s.qualified_name ASC, s.kind ASC, s.start_line ASC, s.start_col ASC,
			         s.end_line ASC, s.end_col ASC, s.stable_key ASC
			LIMIT ? OFFSET ?
		), meta AS (SELECT EXISTS(SELECT 1 FROM matches) AS matched)
		SELECT meta.matched, s.id, s.file_id, s.language, s.kind, s.name, s.qualified_name, s.container_name, s.signature, s.visibility,
		       s.start_line, s.start_col, s.end_line, s.end_col, s.doc_summary, s.stable_key, f.path
		FROM meta
		LEFT JOIN page p ON 1 = 1
		LEFT JOIN symbols s ON s.id = p.id
		LEFT JOIN files f ON f.id = s.file_id
		ORDER BY CASE WHEN s.id IS NULL THEN 0 ELSE 1 END, f.path ASC, s.qualified_name ASC, s.kind ASC,
		         s.start_line ASC, s.start_col ASC, s.end_line ASC, s.end_col ASC, s.stable_key ASC
		`, args...)
		if err != nil {
			return SymbolSearchResult{}, err
		}
		defer rows.Close()
		var result SymbolSearchResult
		for rows.Next() {
			var matched int
			var sym graph.Symbol
			var id, fileID, startLine, startCol, endLine, endCol sql.NullInt64
			var language, kind, name, qualifiedName, container, signature, visibility, docSummary, stableKey, filePath sql.NullString
			if err := rows.Scan(&matched, &id, &fileID, &language, &kind, &name, &qualifiedName, &container, &signature, &visibility,
				&startLine, &startCol, &endLine, &endCol, &docSummary, &stableKey, &filePath); err != nil {
				return SymbolSearchResult{}, err
			}
			result.Matched = matched != 0
			if !id.Valid {
				continue
			}
			sym.ID, sym.FileID = id.Int64, fileID.Int64
			sym.Language, sym.Kind, sym.Name, sym.QualifiedName = language.String, kind.String, name.String, qualifiedName.String
			sym.ContainerName, sym.Signature, sym.Visibility = container.String, signature.String, visibility.String
			sym.Range.StartLine, sym.Range.StartCol = int(startLine.Int64), int(startCol.Int64)
			sym.Range.EndLine, sym.Range.EndCol = int(endLine.Int64), int(endCol.Int64)
			sym.DocSummary, sym.StableKey, sym.FilePath = docSummary.String, stableKey.String, filePath.String
			result.Matches = append(result.Matches, sym)
		}
		return result, rows.Err()
	}

	result, err := search(`
			SELECT s.id
			FROM symbol_fts fts JOIN symbols s ON s.id = fts.symbol_id
			-- Presence and the page share one candidate domain, so the
			-- matched flag can never claim a symbol the page may not show.
			JOIN files f ON f.id = s.file_id AND f.is_deleted = 0
			WHERE s.repo_id = ? AND symbol_fts MATCH ?
	`, repoID, quoteFTS(query))
	if err == nil {
		return result, nil
	}

	return search(`
			SELECT s.id FROM symbols s
			JOIN files f ON f.id = s.file_id AND f.is_deleted = 0
			WHERE s.repo_id = ? AND (s.name LIKE ? OR s.qualified_name LIKE ?)
	`, repoID, "%"+query+"%", "%"+query+"%")
}

func (s *Store) FindSymbolExactResult(ctx context.Context, repoID int64, query string, limit, offset int) (SymbolSearchResult, error) {
	matches, err := s.FindSymbolExact(ctx, repoID, query, limit, offset)
	if err != nil {
		return SymbolSearchResult{}, err
	}
	var found int
	err = s.parserSemanticQueryer(ctx).QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM symbols s
		JOIN files f ON f.id = s.file_id AND f.repo_id = s.repo_id AND f.is_deleted = 0
		WHERE s.repo_id = ? AND (s.name = ? OR s.qualified_name = ?))`, repoID, query, query).Scan(&found)
	return SymbolSearchResult{Matched: found != 0, Matches: matches}, err
}

func (s *Store) searchSymbolsMatched(ctx context.Context, repoID int64, query string) (bool, error) {
	var matched int
	err := s.parserSemanticQueryer(ctx).QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM symbol_fts fts JOIN symbols s ON s.id = fts.symbol_id
		JOIN files f ON f.id = s.file_id AND f.is_deleted = 0
		WHERE s.repo_id = ? AND symbol_fts MATCH ?
	)`, repoID, quoteFTS(query)).Scan(&matched)
	if err == nil {
		return matched != 0, nil
	}
	return s.likeSymbolsMatched(ctx, repoID, query)
}

func (s *Store) likeSymbolsMatched(ctx context.Context, repoID int64, query string) (bool, error) {
	var matched int
	err := s.parserSemanticQueryer(ctx).QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM symbols s
		JOIN files f ON f.id = s.file_id AND f.is_deleted = 0
		WHERE s.repo_id = ? AND (s.name LIKE ? OR s.qualified_name LIKE ?))`, repoID, "%"+query+"%", "%"+query+"%").Scan(&matched)
	return matched != 0, err
}

func (s *Store) FindCallersResult(ctx context.Context, repoID int64, symbol string, symbolID int64, limit, offset int) (NeighborResult, error) {
	ctx, tx, err := s.beginParserSemanticGraphRead(ctx, repoID)
	if err != nil {
		return NeighborResult{}, err
	}
	if tx != nil {
		defer tx.Rollback()
	}
	var ids []int64
	if symbolID != 0 {
		identity, ok, err := s.lookupSymbolIdentity(ctx, repoID, symbolID)
		if err != nil {
			return NeighborResult{}, err
		}
		if !ok {
			return NeighborResult{Callers: []graph.Symbol{}}, nil
		}
		symbol = identity.QualifiedName
		ids = []int64{identity.ID}
	} else {
		var err error
		ids, err = s.lookupQuerySymbolIDs(ctx, repoID, symbol, 0)
		if err != nil {
			return NeighborResult{}, err
		}
	}
	items, err := s.findCallersResolved(ctx, repoID, symbol, ids, limit, offset)
	if err != nil {
		return NeighborResult{}, err
	}
	result := NeighborResult{TargetFound: len(ids) > 0, Callers: []graph.Symbol{}}
	if result.TargetFound {
		result.Callers = items
	} else {
		result.UnresolvedHints = items
	}
	return result, nil
}

func (s *Store) FindCalleesResult(ctx context.Context, repoID int64, symbol string, symbolID int64, limit, offset int) (NeighborResult, error) {
	ctx, tx, err := s.beginParserSemanticGraphRead(ctx, repoID)
	if err != nil {
		return NeighborResult{}, err
	}
	if tx != nil {
		defer tx.Rollback()
	}
	limit, offset = safeLimit(limit), safeOffset(offset)
	var ids []int64
	if symbolID != 0 {
		identity, ok, err := s.lookupSymbolIdentity(ctx, repoID, symbolID)
		if err != nil {
			return NeighborResult{}, err
		}
		if !ok {
			return NeighborResult{Callees: []graph.Symbol{}}, nil
		}
		symbol = identity.QualifiedName
		ids = []int64{identity.ID}
	} else {
		var err error
		ids, err = s.lookupQuerySymbolIDs(ctx, repoID, symbol, 0)
		if err != nil {
			return NeighborResult{}, err
		}
	}
	items, err := s.findCalleesRows(ctx, repoID, ids, limit+1, offset)
	if err != nil {
		return NeighborResult{}, err
	}
	result := NeighborResult{TargetFound: len(ids) > 0, Callees: items}
	if len(items) > limit {
		result.HasMore = true
		next := offset + limit
		result.NextOffset = &next
		result.Callees = items[:limit]
	}
	return result, nil
}

func (s *Store) RelatedTestsResult(ctx context.Context, repoID int64, symbol, file string, limit, offset int) (RelatedTestsResult, error) {
	ctx, tx, err := s.beginParserSemanticGraphRead(ctx, repoID)
	if err != nil {
		return RelatedTestsResult{}, err
	}
	if tx != nil {
		defer tx.Rollback()
	}
	if symbol != "" {
		targetID, err := s.lookupSymbolID(ctx, repoID, symbol, 0)
		found := err == nil
		if errors.Is(err, ErrSymbolNotFound) {
			err = nil
		}
		if err != nil {
			return RelatedTestsResult{}, err
		}
		if !found {
			return RelatedTestsResult{Tests: []RelatedTest{}}, nil
		}
		tests, err := s.relatedTests(ctx, repoID, symbol, file, limit, offset, targetID, true)
		return RelatedTestsResult{TargetFound: found, Tests: tests}, err
	}
	found, err := s.filePresent(ctx, repoID, file)
	if err != nil {
		return RelatedTestsResult{}, err
	}
	tests, err := s.RelatedTests(ctx, repoID, symbol, file, limit, offset)
	return RelatedTestsResult{TargetFound: found, Tests: tests}, err
}

// RelatedTestsForFiles keeps one read snapshot and path-format check for a
// multi-file query. The evidence query remains per file because its target
// identity and strongest-evidence rules are file-scoped.
func (s *Store) RelatedTestsForFiles(ctx context.Context, repoID int64, files []string, limit, offset int) ([][]RelatedTest, error) {
	ctx, tx, err := s.beginParserSemanticGraphRead(ctx, repoID)
	if err != nil {
		return nil, err
	}
	if tx != nil {
		defer tx.Rollback()
	}
	if err := s.RequireCanonicalRepositoryPaths(ctx, repoID); err != nil {
		return nil, err
	}
	out := make([][]RelatedTest, len(files))
	for i, file := range files {
		logical, err := platform.PublicRepositoryPath(file)
		if err != nil {
			return nil, err
		}
		out[i], err = s.relatedTests(ctx, repoID, "", logical, limit, offset, 0, false)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// presenceLookupPath translates one public request path to the stored logical
// identity it addresses, through the same boundary the paired data path uses:
// Store.RelatedTests validates its `file` with platform.PublicRepositoryPath,
// and presence is reported next to that result. Normalizing differently here
// makes Found/Missing describe a different file than Tests -- trimming
// whitespace, for instance, reported " a.go" as present while the test lookup
// asked about the untrimmed name and came back empty. A path that is not a
// valid public spelling addresses no row, so it is simply absent; the data path
// raises the error.
func presenceLookupPath(file string) string {
	logical, err := platform.PublicRepositoryPath(file)
	if err != nil {
		return ""
	}
	return logical
}

// RelatedTestFilesPresent resolves all requested file identities with one
// indexed lookup; the test-result aggregation remains owned by query.Service.
func (s *Store) RelatedTestFilesPresent(ctx context.Context, repoID int64, files []string) ([]bool, error) {
	present := make([]bool, len(files))
	paths := make([]string, 0, len(files))
	seen := map[string]struct{}{}
	for _, file := range files {
		canonical := presenceLookupPath(file)
		if canonical == "" {
			continue
		}
		if _, ok := seen[canonical]; !ok {
			seen[canonical] = struct{}{}
			paths = append(paths, canonical)
		}
	}
	if len(paths) == 0 {
		return present, nil
	}
	found := map[string]struct{}{}
	if err := sqliteBatchedQuery(ctx, s.db, `SELECT path FROM files WHERE repo_id = ? AND is_deleted = 0`, ` AND path IN (%s)`,
		[]any{repoID}, stringSliceToAny(paths), true,
		func(rows *sql.Rows) error {
			var path string
			if err := rows.Scan(&path); err != nil {
				return err
			}
			found[path] = struct{}{}
			return nil
		}); err != nil {
		return nil, err
	}
	for i, file := range files {
		canonical := presenceLookupPath(file)
		_, present[i] = found[canonical]
	}
	return present, nil
}

func (s *Store) filePresent(ctx context.Context, repoID int64, file string) (bool, error) {
	canonical := presenceLookupPath(file)
	if canonical == "" {
		return false, nil
	}
	var id sql.NullInt64
	err := s.parserSemanticQueryer(ctx).QueryRowContext(ctx, `SELECT id FROM files WHERE repo_id = ? AND path = ? AND is_deleted = 0 LIMIT 1`, repoID, canonical).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && id.Valid, err
}

func (s *Store) TraceDependenciesResult(ctx context.Context, repoID int64, symbol, direction string, maxDepth, limit, offset int) (TraceResult, error) {
	ctx, tx, err := s.beginParserSemanticGraphRead(ctx, repoID)
	if err != nil {
		return TraceResult{}, err
	}
	if tx != nil {
		defer tx.Rollback()
	}
	return s.traceDependencies(ctx, repoID, symbol, direction, maxDepth, limit, offset)
}
