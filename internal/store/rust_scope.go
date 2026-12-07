package store

import (
	"context"
	"database/sql"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/isink17/codegraph/internal/graph"
)

type rustScopeFile struct {
	id           int64
	path, module string
	root         string
}
type rustScopeSymbol struct {
	id, file                                     int64
	name, qualified, container, visibility, kind string
}
type rustScopeImport struct {
	file                 int64
	owner, source, local string
	glob, reexport       bool
}
type rustScopeModule struct {
	owner, name, external, visibility string
	file                              int64
	inline                            bool
}

type rustModuleGraph struct {
	moduleFiles   map[string][]int64
	inlineModules map[string]bool
	rootOfFile    map[int64]string
	fileByPath    map[string]int64
}

func buildRustModuleGraph(files map[int64]rustScopeFile, decls []rustScopeModule, rootPath func(string) string) rustModuleGraph {
	graph := rustModuleGraph{
		moduleFiles:   map[string][]int64{},
		inlineModules: map[string]bool{},
		rootOfFile:    map[int64]string{},
		fileByPath:    make(map[string]int64, len(files)),
	}
	for _, f := range files {
		if root := rootPath(f.path); root != "" {
			graph.rootOfFile[f.id] = root
			graph.moduleFiles[root+"\x00crate"] = append(graph.moduleFiles[root+"\x00crate"], f.id)
		}
	}
	for id, f := range files {
		graph.fileByPath[f.path] = id
	}

	inlineDecls := map[rustValueKey]bool{}
	for _, m := range decls {
		if m.inline {
			inlineDecls[rustValueKey{file: m.file, owner: m.owner, name: m.name}] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, m := range decls {
			root := graph.rootOfFile[m.file]
			if root == "" {
				continue
			}
			key := root + "\x00" + m.owner + "::" + m.name
			if m.inline {
				if len(graph.moduleFiles[key]) == 0 {
					graph.moduleFiles[key] = []int64{m.file}
					graph.inlineModules[key] = true
					changed = true
				}
				continue
			}
			stem, ok := rustExternalModuleStem(m, files[m.file], inlineDecls)
			if !ok {
				continue
			}
			matches := []int64{}
			for _, candidate := range [2]string{stem + ".rs", stem + "/mod.rs"} {
				if id, ok := graph.fileByPath[candidate]; ok {
					matches = append(matches, id)
				}
			}
			if len(matches) != 1 || len(graph.moduleFiles[key]) != 0 {
				continue
			}
			graph.moduleFiles[key] = matches
			if prior := graph.rootOfFile[matches[0]]; prior != "" && prior != root {
				graph.rootOfFile[matches[0]] = ""
			} else {
				graph.rootOfFile[matches[0]] = root
			}
			changed = true
		}
	}
	return graph
}

// rustExternalModuleStem is the source stem rustc reads for an out-of-line
// `mod name;`: the declaring file's module directory (external_path), one
// directory per inline module around the declaration, then the name. It is
// false when an inline module on that path has no declaration row: an
// attribute on it (#[path], cfg, an attribute macro) may move or remove it, so
// the child is left unlinked rather than matched to another crate-local file.
func rustExternalModuleStem(m rustScopeModule, file rustScopeFile, inlineDecls map[rustValueKey]bool) (string, bool) {
	below, ok := strings.CutPrefix(m.owner, file.module)
	if !ok || (below != "" && !strings.HasPrefix(below, "::")) {
		return "", false
	}
	parts := []string{path.Dir(file.path), path.Dir(m.external)}
	owner := file.module
	for _, inline := range strings.Split(below, "::")[1:] {
		if !inlineDecls[rustValueKey{file: m.file, owner: owner, name: inline}] {
			return "", false
		}
		owner += "::" + inline
		parts = append(parts, inline)
	}
	return path.Join(append(parts, path.Base(m.external))...), true
}

// rustValueItems is what the parser recorded in module scopes that binds no
// symbol: declared value names (const, static, extern-block items) and
// modules holding an item macro invocation, whose expansion is unread and so
// may declare anything. Both are keyed by the persisted owner spelling, the
// one an import uses, and by the file that holds them.
type rustValueItems struct {
	decl  map[rustValueKey]bool // owner scope and declared name
	macro map[rustValueKey]bool // owner scope; name is always ""
	// unproven holds declarations an unknown attribute macro may have
	// rewritten or dropped: owner scope and qualified name, or a prefix of the
	// qualified names below it.
	unproven map[rustValueKey]bool
}
type rustValueKey struct {
	file        int64
	owner, name string
}

// RustResolutionStats is bounded-work evidence for one Rust resolver batch.
// It is intentionally not a runtime counter or a public product setting.
type RustResolutionStats struct {
	AffectedCrates        int
	AffectedModules       int
	AffectedEdges         int
	CandidateRows         int
	ReExportNodesVisited  int
	ReExportEvidenceLoads int
	BatchInvalidationOps  int
	BatchApplyOps         int
}

// conventionalRustRoot returns path itself when its file name is lib.rs or
// main.rs, and "" otherwise. path is a stored files.path, so the file name is
// whatever follows the last '/'; a backslash never separates directories.
func conventionalRustRoot(path string) string {
	base := path[strings.LastIndex(path, "/")+1:]
	if base == "lib.rs" || base == "main.rs" {
		return path
	}
	return ""
}

// rustCrateRootPredicateParams is how many parameters one crate root binds in
// rustCrateRootPredicate: the persisted root, the root path, and the directory
// prefix. Every batched Rust statement budgets from this.
const rustCrateRootPredicateParams = 3

// rustCrateRootPredicate renders the crate-membership predicate for one batch
// of crate roots: membership already persisted on the evidence row, or a file
// at or under the root's directory whose membership has not been persisted
// yet. It is a *discovery* predicate -- it decides which rows a statement
// loads, never which memberships are true.
//
// crate_root and files.path share one logical spelling: '/' is the only
// directory separator, so the root matches by exact stored identity and a
// descendant by a LIKE prefix filter on the root's '/'-terminated directory
// (a discovery superset; the graph decides membership). A backslash in
// files.path is filename data and never puts a file under a root.
func rustCrateRootPredicate(fileAlias, evidenceAlias string, roots []string) (string, []any) {
	args := make([]any, 0, len(roots)*rustCrateRootPredicateParams)
	for _, root := range roots {
		args = append(args, root)
	}
	paths := make([]any, 0, len(roots))
	likes := make([]string, 0, len(roots))
	likeArgs := make([]any, 0, len(roots))
	for _, root := range roots {
		dir := root[:strings.LastIndex(root, "/")+1]
		paths = append(paths, root)
		likes = append(likes, fileAlias+".path LIKE ?")
		likeArgs = append(likeArgs, dir+"%")
	}
	args = append(args, paths...)
	args = append(args, likeArgs...)
	// The directory tests are a chain rather than a list because they are
	// prefix matches. Everything that can be an IN list is one, which keeps the
	// expression-tree depth linear in the batch instead of multiplying it --
	// SQLite caps that depth independently of the parameter count.
	return "(" + evidenceAlias + ".crate_root IN (" + sqlitePlaceholders(len(roots)) + ") OR (" +
		evidenceAlias + ".crate_root='' AND (" + fileAlias + ".path IN (" + sqlitePlaceholders(len(paths)) + ") OR " +
		strings.Join(likes, " OR ") + ")))", args
}

// sortedRustRoots is the deterministic root order every batched Rust statement
// uses. Batching must be transport only, so the order cannot depend on map
// iteration.
func sortedRustRoots(roots map[string]struct{}) []string {
	out := make([]string, 0, len(roots))
	for root := range roots {
		out = append(out, root)
	}
	sort.Strings(out)
	return out
}

// rustRootPredicateMaxRoots bounds a batch by SQLite's expression-tree depth,
// which is capped independently of the parameter count (SQLITE_MAX_EXPR_DEPTH,
// 1000 by default). One root contributes one term to the left-deep OR chain of
// directory prefix tests, so the parameter budget alone would stop protecting
// the statement if sqliteInClauseBatchSize were ever raised.
const rustRootPredicateMaxRoots = 150

// rustRootBatches slices crate roots into groups whose predicate fits the
// shared SQLite parameter budget alongside fixedArgs fixed parameters. An
// arbitrary number of affected crates is supported; the caller is responsible
// for aggregating every batch before deciding anything, because a batch
// boundary is not a crate boundary.
// rustRootBatchSize is how many crate roots one statement may carry alongside
// fixedArgs fixed parameters, under both the parameter budget and the
// expression-depth ceiling.
func rustRootBatchSize(fixedArgs int) int {
	return min(sqliteBatchSize(fixedArgs, rustCrateRootPredicateParams), rustRootPredicateMaxRoots)
}

func rustRootBatches(fixedArgs int, roots []string) ([][]string, error) {
	size := rustRootBatchSize(fixedArgs)
	if size == 0 {
		return nil, errSQLiteBatchImpossible
	}
	batches := make([][]string, 0, (len(roots)+size-1)/size)
	for start := 0; start < len(roots); start += size {
		batches = append(batches, roots[start:min(start+size, len(roots))])
	}
	return batches, nil
}

// rustScopedFileIDs answers which Rust files a set of crate roots covers. It
// resolves the root fan-out once, so every consumer can then bound its own
// statements by file id instead of re-binding three parameters per root. A nil
// root set means "no Rust scoping"; an empty result means no Rust file
// qualifies.
func (s *Store) rustScopedFileIDs(ctx context.Context, repoID int64, roots map[string]struct{}) (map[int64]struct{}, error) {
	if roots == nil {
		return nil, nil
	}
	return rustScopedFileIDs(ctx, s.db, repoID, sortedRustRoots(roots))
}

func rustScopedFileIDs(ctx context.Context, q queryContexter, repoID int64, roots []string) (map[int64]struct{}, error) {
	scoped := map[int64]struct{}{}
	if len(roots) == 0 {
		return scoped, nil
	}
	batches, err := rustRootBatches(1, roots)
	if err != nil {
		return nil, err
	}
	for _, batch := range batches {
		predicate, predicateArgs := rustCrateRootPredicate("f", "e", batch)
		query := `SELECT f.id FROM files f JOIN file_scope_evidence e ON e.file_id=f.id AND e.repo_id=f.repo_id WHERE f.repo_id=? AND f.language='rust' AND ` + predicate
		if err := sqliteScanRows(ctx, q, query, append([]any{repoID}, predicateArgs...), func(rows *sql.Rows) error {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			scoped[id] = struct{}{}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return scoped, nil
}

// updateRustCrateRoots persists recomputed crate membership.
//
// crate_root is derived evidence of *currently proven* membership, not an
// append-only historical claim, so a file whose membership can no longer be
// proven is written back empty. Writing only non-empty roots would let a
// removed `mod` declaration keep its old crate and make an incremental update
// resolve edges a fresh index leaves unresolved.
//
// One row binds three parameters -- the CASE pair plus its IN entry -- on top
// of the single fixed repo id, so the batch size comes from that arithmetic
// rather than a hardcoded constant.
func updateRustCrateRoots(ctx context.Context, q execContexter, repoID int64, ids []int64, roots map[int64]string) error {
	if len(ids) == 0 {
		return nil
	}
	size := sqliteBatchSize(1, 3)
	if size == 0 {
		return errSQLiteBatchImpossible
	}
	for start := 0; start < len(ids); start += size {
		batch := ids[start:min(start+size, len(ids))]
		cases := make([]string, 0, len(batch))
		args := make([]any, 0, 1+len(batch)*3)
		for _, id := range batch {
			cases = append(cases, "WHEN ? THEN ?")
			args = append(args, id, roots[id])
		}
		args = append(args, repoID)
		args = append(args, int64SliceToAny(batch)...)
		query := `UPDATE file_scope_evidence SET crate_root=CASE file_id ` + strings.Join(cases, " ") +
			` ELSE crate_root END WHERE repo_id=? AND file_id IN (` + sqlitePlaceholders(len(batch)) + `)`
		if _, err := q.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) rustRootsForPaths(ctx context.Context, repoID int64, paths []string) (map[string]struct{}, error) {
	wanted := make([]string, 0, len(paths))
	seen := map[string]struct{}{}
	// paths are logical `files.path` identities and are looked up byte for
	// byte; a backslash is filename data on every host.
	for _, canonical := range paths {
		if canonical == "" {
			continue
		}
		if _, ok := seen[canonical]; !ok {
			seen[canonical] = struct{}{}
			wanted = append(wanted, canonical)
		}
	}
	roots := map[string]struct{}{}
	for start := 0; start < len(wanted); start += sqliteInClauseBatchSize {
		end := min(start+sqliteInClauseBatchSize, len(wanted))
		q := `SELECT f.path,COALESCE(e.crate_root,'') FROM files f LEFT JOIN file_scope_evidence e ON e.file_id=f.id AND e.repo_id=f.repo_id WHERE f.repo_id=? AND f.language='rust' AND f.path IN (` + sqlitePlaceholders(end-start) + `)`
		args := make([]any, 0, end-start+1)
		args = append(args, repoID)
		for _, path := range wanted[start:end] {
			args = append(args, path)
		}
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var path, root string
			if err := rows.Scan(&path, &root); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if root == "" {
				root = conventionalRustRoot(path)
			}
			if root != "" {
				roots[root] = struct{}{}
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	// Replacing a non-root Rust file rewrites its scope row before resolution,
	// so that row cannot seed its own crate. Recover a unique root in the same
	// directory from the surviving root evidence; ambiguous sibling roots stay
	// unresolved rather than widening the affected set.
	if len(roots) == 0 {
		rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT crate_root FROM file_scope_evidence WHERE repo_id=? AND language='rust' AND crate_root!=''`, repoID)
		if err != nil {
			return nil, err
		}
		var candidates []string
		for rows.Next() {
			var root string
			if err := rows.Scan(&root); err != nil {
				_ = rows.Close()
				return nil, err
			}
			candidates = append(candidates, root)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if len(candidates) == 0 {
			rows, err := s.db.QueryContext(ctx, `SELECT path FROM files WHERE repo_id=? AND language='rust' AND is_deleted=0 AND (path LIKE '%/lib.rs' OR path LIKE '%/main.rs' OR path IN ('lib.rs','main.rs'))`, repoID)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var path string
				if err := rows.Scan(&path); err != nil {
					_ = rows.Close()
					return nil, err
				}
				// The stored path is the crate root identity crate_root
				// persists; it is used byte for byte.
				candidates = append(candidates, path)
			}
			if err := rows.Close(); err != nil {
				return nil, err
			}
		}
		for _, path := range wanted {
			matched := ""
			for _, root := range candidates {
				dir := root[:strings.LastIndex(root, "/")+1]
				if strings.HasPrefix(path, dir) {
					if matched != "" {
						matched = ""
						break
					}
					matched = root
				}
			}
			if matched != "" {
				roots[matched] = struct{}{}
			}
		}
	}
	// Changed evidence rows lose their crate_root, and the edge pass that
	// recomputes membership runs only when a Rust edge is selected. Recompute
	// it here from the declaration graph so a batch with no Rust edges still
	// persists exactly the membership a fresh index proves -- never the
	// discovered root stamped onto files it does not declare.
	if len(roots) > 0 {
		if _, err := s.resolveRustModuleScopeStandaloneWithStats(ctx, repoID, map[int64]struct{}{}, nil, roots); err != nil {
			return nil, err
		}
	}
	return roots, nil
}

func (s *Store) rustNamesForChangedPaths(ctx context.Context, repoID int64, roots map[string]struct{}) ([]string, error) {
	return rustNamesForChangedPaths(ctx, s.db, repoID, roots)
}

func rustNamesForChangedPaths(ctx context.Context, q execQuerier, repoID int64, roots map[string]struct{}) ([]string, error) {
	if len(roots) == 0 {
		return nil, nil
	}
	batches, err := rustRootBatches(1, sortedRustRoots(roots))
	if err != nil {
		return nil, err
	}
	// Every batch is read before anything is returned, and the names are
	// collapsed into a set and sorted afterwards, so the result is exactly what
	// one hypothetical unlimited DISTINCT ... ORDER BY statement would produce.
	unique := map[string]struct{}{}
	for _, batch := range batches {
		predicate, predicateArgs := rustCrateRootPredicate("f", "e", batch)
		query := `SELECT DISTINCT x.dst_name FROM edges x JOIN files f ON f.id=x.file_id JOIN file_scope_evidence e ON e.file_id=f.id AND e.repo_id=f.repo_id WHERE x.repo_id=? AND f.language='rust' AND x.dst_name!='' AND ` + predicate
		if err := sqliteScanRows(ctx, q, query, append([]any{repoID}, predicateArgs...), func(rows *sql.Rows) error {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			unique[name] = struct{}{}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	if len(unique) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(unique))
	for name := range unique {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func (s *Store) invalidateRustBindingsForRoots(ctx context.Context, repoID int64, roots map[string]struct{}) error {
	return invalidateRustBindingsForRoots(ctx, s.db, repoID, roots)
}

func invalidateRustBindingsForRoots(ctx context.Context, q execQuerier, repoID int64, roots map[string]struct{}) error {
	if len(roots) == 0 {
		return nil
	}
	batches, err := rustRootBatches(2, sortedRustRoots(roots))
	if err != nil {
		return err
	}
	// Clearing is idempotent, so a row matched by two batches is simply cleared
	// twice; what matters is that every batch runs, or a crate past the first
	// batch would keep stale bindings.
	for _, batch := range batches {
		predicate, predicateArgs := rustCrateRootPredicate("f", "se", batch)
		query := `UPDATE edges SET ` + resolverClearResolutionSQL + ` WHERE repo_id=? AND resolution_strategy IN ('rust_module_scope','rust_use_scope','rust_associated_function') AND file_id IN (SELECT f.id FROM files f JOIN file_scope_evidence se ON se.file_id=f.id AND se.repo_id=f.repo_id WHERE f.repo_id=? AND f.language='rust' AND ` + predicate + `)`
		args := append([]any{repoID, repoID}, predicateArgs...)
		if _, err := q.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return nil
}

// resolveRustModuleScope is deliberately conservative: Rust edges are decided
// here or remain unresolved; generic repository-name strategies never see them.
func resolveRustModuleScope(ctx context.Context, tx *sql.Tx, repoID int64, only map[int64]struct{}) (map[int64]struct{}, error) {
	return resolveRustModuleScopeWithStats(ctx, tx, repoID, only, nil, nil)
}

func resolveRustModuleScopeWithStats(ctx context.Context, tx *sql.Tx, repoID int64, only map[int64]struct{}, stats *RustResolutionStats, selectedRoots map[string]struct{}) (map[int64]struct{}, error) {
	rootPath := conventionalRustRoot
	// Incremental scope is bounded by the selected callers' proven crate roots.
	// Newly written evidence may not have crate_root yet, so conventional root
	// paths are accepted as a temporary seed and are validated by the graph.
	callerFiles := map[int64]struct{}{}
	roots := map[string]struct{}{}
	// Changed root files may contain only module declarations and no edges.
	// Keep their path-derived discovery seeds; membership is proven below.
	for root := range selectedRoots {
		roots[root] = struct{}{}
	}
	if only != nil && len(only) > 0 {
		ids := make([]int64, 0, len(only))
		for id := range only {
			ids = append(ids, id)
		}
		for _, chunk := range chunkInt64s(ids, sqliteInClauseBatchSize) {
			rows, err := tx.QueryContext(ctx, `SELECT f.id,f.path,COALESCE(e.crate_root,'') FROM edges x JOIN files f ON f.id=x.file_id LEFT JOIN file_scope_evidence e ON e.file_id=f.id AND e.repo_id=f.repo_id WHERE x.repo_id=? AND x.id IN (`+sqlitePlaceholders(len(chunk))+`)`, append([]any{repoID}, int64SliceToAny(chunk)...)...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var fileID int64
				var path, root string
				if err := rows.Scan(&fileID, &path, &root); err != nil {
					_ = rows.Close()
					return nil, err
				}
				callerFiles[fileID] = struct{}{}
				if root == "" {
					root = rootPath(path)
				}
				if root != "" {
					roots[root] = struct{}{}
				}
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if err := rows.Close(); err != nil {
				return nil, err
			}
		}
	}
	rootList := sortedRustRoots(roots)
	if stats != nil {
		stats.AffectedCrates = len(rootList)
	}
	// The crate-root fan-out is resolved once, into a file-id set, instead of
	// being re-bound (three parameters per root) into every statement below.
	// That keeps an arbitrary number of affected crates inside the shared
	// parameter budget and, more importantly, keeps the SQL batch boundary out
	// of the semantics: the complete file set is known before anything is
	// loaded, so no decision is ever taken on a partial view.
	filtered := only != nil
	var scopedFiles []any
	if filtered {
		scoped := map[int64]struct{}{}
		if len(rootList) > 0 {
			var err error
			scoped, err = rustScopedFileIDs(ctx, tx, repoID, rootList)
			if err != nil {
				return nil, err
			}
		}
		// Rootless selected callers still own same-file associated functions.
		// Including their file does not assert crate or module membership.
		for id := range callerFiles {
			scoped[id] = struct{}{}
		}
		ids := make([]int64, 0, len(scoped))
		for id := range scoped {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		scopedFiles = int64SliceToAny(ids)
	}
	const scopeClause = " AND f.id IN (%s)"

	files := map[int64]rustScopeFile{}
	if err := sqliteBatchedQuery(ctx, tx,
		`SELECT f.id,f.path,e.module_path,e.crate_root FROM files f JOIN file_scope_evidence e ON e.file_id=f.id AND e.repo_id=f.repo_id WHERE f.repo_id=? AND f.language='rust' AND f.is_deleted=0`,
		scopeClause, []any{repoID}, scopedFiles, filtered,
		func(rows *sql.Rows) error {
			var f rustScopeFile
			if err := rows.Scan(&f.id, &f.path, &f.module, &f.root); err != nil {
				return err
			}
			files[f.id] = f
			return nil
		}); err != nil {
		return nil, err
	}
	if stats != nil {
		stats.AffectedModules = len(files)
	}
	imports := []rustScopeImport{}
	if err := sqliteBatchedQuery(ctx, tx,
		`SELECT i.file_id,i.owner_module,i.source_specifier,i.local_name,i.wildcard,i.is_reexport FROM scope_import_evidence i JOIN files f ON f.id=i.file_id JOIN file_scope_evidence e ON e.file_id=f.id AND e.repo_id=f.repo_id WHERE i.repo_id=? AND i.language='rust'`,
		scopeClause, []any{repoID}, scopedFiles, filtered,
		func(rows *sql.Rows) error {
			var i rustScopeImport
			var glob, re int
			if err := rows.Scan(&i.file, &i.owner, &i.source, &i.local, &glob, &re); err != nil {
				return err
			}
			i.glob = glob != 0
			i.reexport = re != 0
			imports = append(imports, i)
			return nil
		}); err != nil {
		return nil, err
	}
	if stats != nil {
		stats.ReExportEvidenceLoads = 1
	}
	importsBy := map[int64][]rustScopeImport{}
	for _, i := range imports {
		importsBy[i.file] = append(importsBy[i.file], i)
	}
	// A module path is only meaningful inside its crate.  Keep the root in the
	// key; `crate::util` in two targets of one repository is not one scope.
	//
	// Membership is derived from primary evidence only: a conventional crate
	// root proves itself, and the declaration graph below propagates from
	// there. The persisted crate_root deliberately seeds nothing -- it is a
	// cache of a previous recomputation, and letting it seed membership would
	// let it prove itself after the `mod` declaration behind it disappeared.
	decls := []rustScopeModule{}
	if err := sqliteBatchedQuery(ctx, tx,
		`SELECT m.file_id,m.owner_module,m.module_name,m.external_path,m.is_inline,m.visibility FROM rust_module_evidence m JOIN files f ON f.id=m.file_id JOIN file_scope_evidence e ON e.file_id=f.id AND e.repo_id=f.repo_id WHERE m.repo_id=?`,
		scopeClause, []any{repoID}, scopedFiles, filtered,
		func(rows *sql.Rows) error {
			var m rustScopeModule
			var inline int
			if err := rows.Scan(&m.file, &m.owner, &m.name, &m.external, &inline, &m.visibility); err != nil {
				return err
			}
			m.inline = inline != 0
			decls = append(decls, m)
			return nil
		}); err != nil {
		return nil, err
	}
	moduleGraph := buildRustModuleGraph(files, decls, rootPath)
	moduleFiles, inlineModules := moduleGraph.moduleFiles, moduleGraph.inlineModules
	rootOfFile := moduleGraph.rootOfFile
	moduleProven := func(root, module string) bool {
		if root == "" {
			return false
		}
		parts := strings.Split(module, "::")
		if len(parts) == 0 || parts[0] != "crate" {
			return false
		}
		return len(moduleFiles[root+"\x00"+module]) == 1
	}
	// Persist over every loaded file, not only the ones with a proven root: a
	// file that lost its membership must have its cached crate_root cleared, or
	// the next incremental run would still see it in the crate. A row already
	// holding its recomputed value is left alone.
	persistIDs := make([]int64, 0, len(files))
	for id, f := range files {
		if f.root != rootOfFile[id] {
			persistIDs = append(persistIDs, id)
		}
	}
	slices.Sort(persistIDs)
	if err := updateRustCrateRoots(ctx, tx, repoID, persistIDs, rootOfFile); err != nil {
		return nil, err
	}
	// A membership-only pass selects no edge: nothing below can change the
	// database or the result.
	if only != nil && len(only) == 0 {
		return map[int64]struct{}{}, nil
	}
	symbols := map[int64]rustScopeSymbol{}
	var byQ map[string][]rustScopeSymbol
	if err := sqliteBatchedQuery(ctx, tx,
		`SELECT s.id,s.file_id,s.name,s.qualified_name,s.container_name,s.visibility,s.kind FROM symbols s JOIN files f ON f.id=s.file_id JOIN file_scope_evidence e ON e.file_id=f.id AND e.repo_id=f.repo_id WHERE s.repo_id=? AND s.language='rust'`,
		scopeClause, []any{repoID}, scopedFiles, filtered,
		func(rows *sql.Rows) error {
			var s rustScopeSymbol
			if err := rows.Scan(&s.id, &s.file, &s.name, &s.qualified, &s.container, &s.visibility, &s.kind); err != nil {
				return err
			}
			symbols[s.id] = s
			return nil
		}); err != nil {
		return nil, err
	}
	valueItems := rustValueItems{decl: map[rustValueKey]bool{}, macro: map[rustValueKey]bool{}, unproven: map[rustValueKey]bool{}}
	if err := sqliteBatchedQuery(ctx, tx,
		`SELECT v.file_id,v.owner_module,v.name,v.kind FROM rust_value_item_evidence v JOIN files f ON f.id=v.file_id JOIN file_scope_evidence e ON e.file_id=f.id AND e.repo_id=f.repo_id WHERE v.repo_id=?`,
		scopeClause, []any{repoID}, scopedFiles, filtered,
		func(rows *sql.Rows) error {
			var file int64
			var owner, name, kind string
			if err := rows.Scan(&file, &owner, &name, &kind); err != nil {
				return err
			}
			if kind == graph.RustValueItemMacro {
				valueItems.macro[rustValueKey{file: file, owner: owner}] = true
			} else if kind == graph.RustValueItemUnproven {
				valueItems.unproven[rustValueKey{file: file, name: name}] = true
			} else {
				valueItems.decl[rustValueKey{file: file, owner: owner, name: name}] = true
			}
			return nil
		}); err != nil {
		return nil, err
	}
	for id, f := range files {
		f.root = rootOfFile[id]
		files[id] = f
	}
	// fileViews lists, per file, the module keys the file alone holds as a file
	// module: the lookup views its symbols and value items are re-homed under.
	fileViews := map[int64][]string{}
	for key, members := range moduleFiles {
		if len(members) == 1 && !inlineModules[key] {
			fileViews[members[0]] = append(fileViews[members[0]], key)
		}
	}
	type rustDeclKey struct{ owner, name string }
	declsBy := map[rustDeclKey][]rustScopeModule{}
	for _, m := range decls {
		k := rustDeclKey{m.owner, m.name}
		declsBy[k] = append(declsBy[k], m)
	}
	importsByOwner := map[string][]rustScopeImport{}
	for _, im := range imports {
		importsByOwner[im.owner] = append(importsByOwner[im.owner], im)
	}
	// Parser paths are provisional for files that can also be bin roots (for
	// example src/bin/util.rs). The declaration graph is authoritative. A file
	// may safely have several memberships, so add one lookup view per proven
	// membership rather than overwriting the persisted symbol identity.
	candidateModule := func(c rustScopeSymbol) string {
		module := strings.TrimSuffix(c.qualified, "::"+c.name)
		if c.container != "" && strings.Contains(c.qualified, "::"+c.container+"::") {
			module = strings.TrimSuffix(c.qualified, "::"+c.container+"::"+c.name)
		}
		return module
	}
	byQ = map[string][]rustScopeSymbol{}
	// unprovenSymbol reports whether an unknown attribute macro sits on the
	// symbol or on an item holding it in its own file, and may have renamed or
	// dropped it. Such a symbol answers no call.
	unprovenSymbol := func(c rustScopeSymbol) bool {
		for q := c.qualified; q != ""; {
			if valueItems.unproven[rustValueKey{file: c.file, name: q}] {
				return true
			}
			i := strings.LastIndex(q, "::")
			if i < 0 {
				break
			}
			q = q[:i]
		}
		return false
	}
	for _, original := range symbols {
		if unprovenSymbol(original) {
			continue
		}
		added := false
		// A file module's view carries each symbol at the same place below
		// the file as the parser put it: a top-level item directly in the
		// module, an inline `mod x` item under `x`. An inline module's own
		// key is not a view of the whole file; its items are reached through
		// the file module's view, and the file's other items are not its.
		own := candidateModule(original)
		below, inFile := strings.CutPrefix(own, files[original.file].module)
		inFile = inFile && (below == "" || strings.HasPrefix(below, "::"))
		for _, key := range fileViews[original.file] {
			sep := strings.IndexByte(key, 0)
			if sep < 0 || !inFile {
				continue
			}
			module := key[sep+1:]
			s := original
			if module != "crate" || below != "" {
				module += below
				s.qualified = module + "::" + s.name
				if s.container != "" && s.container != own {
					s.qualified = module + "::" + s.container + "::" + s.name
				}
			}
			byQ[s.qualified] = append(byQ[s.qualified], s)
			added = true
		}
		if !added {
			byQ[original.qualified] = append(byQ[original.qualified], original)
		}
	}
	// A module's value items, seen from a module path the way byQ sees its
	// symbols: a file module's own scope and each inline module below it,
	// under every module the declaration graph proves the file holds. The
	// persisted owner spelling is kept as well, which only adds refusals.
	type rustModuleView struct {
		root, module, name string
	}
	viewDecl, viewMacro := map[rustModuleView]bool{}, map[rustModuleView]bool{}
	addView := func(file int64, owner, name string, into map[rustModuleView]bool) {
		if root := rootOfFile[file]; root != "" {
			into[rustModuleView{root, owner, name}] = true
		}
		below, inFile := strings.CutPrefix(owner, files[file].module)
		if !inFile || (below != "" && !strings.HasPrefix(below, "::")) {
			return
		}
		for _, key := range fileViews[file] {
			if sep := strings.IndexByte(key, 0); sep >= 0 {
				into[rustModuleView{key[:sep], key[sep+1:] + below, name}] = true
			}
		}
	}
	for k := range valueItems.decl {
		addView(k.file, k.owner, k.name, viewDecl)
	}
	for k := range valueItems.macro {
		addView(k.file, k.owner, "", viewMacro)
	}
	// shadowsGlobs reports whether module, in crate root, declares name in the
	// value namespace without a symbol, or holds an item macro that may: either
	// hides every glob import of that name there, whatever its visibility.
	shadowsGlobs := func(root, module, name string) bool {
		return viewDecl[rustModuleView{root, module, name}] || viewMacro[rustModuleView{root, module, ""}]
	}
	moduleMember := func(module string, id int64, caller int64) bool {
		root := rootOfFile[caller]
		for _, member := range moduleFiles[root+"\x00"+module] {
			if member == id && root != "" && rootOfFile[member] == root {
				return true
			}
		}
		return false
	}
	// inCallerCrate reports whether the candidate's file is proven to hold its
	// module in the caller's crate.
	inCallerCrate := func(c rustScopeSymbol, caller rustScopeFile) bool {
		module := candidateModule(c)
		return c.file == caller.id || (moduleProven(rootOfFile[caller.id], module) && moduleMember(module, c.file, caller.id))
	}
	// globModules holds every crate root and module that imports by glob. A
	// glob may put a function in the module's value namespace beside a type of
	// its own. Every glob counts, whatever its visibility: the parser records
	// `pub` but not `pub(crate)` or `pub(super)`, so a glob that looks private
	// may still be visible to the caller.
	globModules := map[[2]string]bool{}
	for _, im := range imports {
		if root := rootOfFile[im.file]; im.glob && root != "" {
			globModules[[2]string{root, im.owner}] = true
		}
	}
	moduleHasGlob := func(module string, caller rustScopeFile) bool {
		root := rootOfFile[caller.id]
		return root != "" && globModules[[2]string{root, module}]
	}
	// ownTypeItem reports a module or non-function item named name declared in
	// owner, in the caller's crate: what a path's first segment, resolved in
	// the type namespace, finds before any glob.
	ownTypeItem := func(owner, name string, caller rustScopeFile) bool {
		for _, m := range declsBy[rustDeclKey{owner, name}] {
			if rootOfFile[m.file] != "" && rootOfFile[m.file] == rootOfFile[caller.id] {
				return true
			}
		}
		for _, c := range byQ[owner+"::"+name] {
			if c.kind != "function" && inCallerCrate(c, caller) {
				return true
			}
		}
		return false
	}
	// A private impl method is an inherent impl's: a trait impl's items are
	// recorded with their own visibility, which nothing here binds. An
	// inherent `m` is what `Type::m` finds first, and a type has at most one
	// (E0592). It answers only when the impl names its type as a bare
	// identifier, so the caller's path names that type in the same module.
	privateMethodProven := func(c rustScopeSymbol) bool {
		return c.container == candidateModule(c) || rustPlainIdent(c.container)
	}
	eligible := func(c rustScopeSymbol, caller rustScopeFile) bool {
		module := candidateModule(c)
		// A private item (`pub(self)` says the same) is visible in its own
		// module and every module nested in it. Both modules must be facts,
		// not path guesses:
		//   - the candidate is judged in its persisted module only. The lookup
		//     views re-home every symbol of a file under each module the file
		//     holds, inline ones included, which is safe for an item anyone
		//     may see but not for one only its own module may.
		//   - caller.module is the parser's reading of the file path, so it
		//     counts only when the declaration graph proves the caller's file
		//     holds that module (or the item is in the caller's own file).
		//     The file's module is the caller's module or an ancestor of it,
		//     so this can only under-approximate.
		if c.visibility == "private" || c.visibility == "restricted:self" {
			if c.qualified != symbols[c.id].qualified || !privateMethodProven(c) {
				return false
			}
			if c.file != caller.id && !(moduleProven(rootOfFile[caller.id], caller.module) && moduleMember(caller.module, caller.id, caller.id)) {
				return false
			}
			return caller.module == module || strings.HasPrefix(caller.module, module+"::")
		}
		if c.visibility == "public" {
			return true
		}
		if c.visibility == "restricted:crate" {
			return rootOfFile[c.file] != "" && rootOfFile[c.file] == rootOfFile[caller.id]
		}
		if c.visibility == "restricted:super" {
			parent := module[:max(0, strings.LastIndex(module, "::"))]
			return parent != "" && (caller.module == parent || strings.HasPrefix(caller.module, parent+"::"))
		}
		return false
	}
	// reexportVisible reports whether module, in crate root, sees c, and so
	// whether a re-export from module may pass c on.
	reexportVisible := func(c rustScopeSymbol, module, root string) bool {
		switch c.visibility {
		case "public":
			return true
		case "restricted:crate":
			return rootOfFile[c.file] == root
		case "restricted:super":
			declared := candidateModule(c)
			parent := declared[:max(0, strings.LastIndex(declared, "::"))]
			return parent != "" && (module == parent || strings.HasPrefix(module, parent+"::"))
		}
		return false
	}
	resolvePath := func(raw, owner string) string {
		// Since the 2018 edition a leading `::` names an extern crate, never
		// a module of this crate, and external crates are not modelled.
		if strings.HasPrefix(raw, "::") {
			return ""
		}
		p := strings.Split(raw, "::")
		if len(p) == 0 || p[0] == "" {
			return ""
		}
		switch p[0] {
		case "crate":
			owner, p = "crate", p[1:]
		case "self":
			p = p[1:]
		default:
			for len(p) > 0 && p[0] == "super" {
				// A module owner is `crate` or below it; anything else has
				// no parent module to name.
				if owner != "crate" && !strings.HasPrefix(owner, "crate::") {
					return ""
				}
				if i := strings.LastIndex(owner, "::"); i >= 0 {
					owner = owner[:i]
				} else {
					owner = "crate"
				}
				p = p[1:]
			}
		}
		// A bare `crate`, `self` or `super` (the source of `use super::*`)
		// names the module itself.
		if len(p) == 0 {
			return owner
		}
		return owner + "::" + strings.Join(p, "::")
	}
	// importedTypeItem reports a module or non-function item at path p that
	// module owner can see. rustc resolves each namespace of an import on its
	// own, so an import whose type-namespace item owner cannot see binds only
	// a value, and a path through it finds a glob or prelude item instead.
	// `pub(super)` and `pub(in path)` modules are not proven here.
	importedTypeItem := func(p, owner string, caller rustScopeFile) bool {
		i := strings.LastIndex(p, "::")
		root := rootOfFile[caller.id]
		if i < 0 || root == "" {
			return false
		}
		parent, name := p[:i], p[i+2:]
		for _, m := range declsBy[rustDeclKey{parent, name}] {
			if rootOfFile[m.file] != root {
				continue
			}
			switch m.visibility {
			case "public", "restricted:crate":
				return true
			case "private", "restricted:self":
				if owner == parent || strings.HasPrefix(owner, parent+"::") {
					return true
				}
			}
		}
		for _, c := range byQ[p] {
			if c.kind != "function" && eligible(c, caller) && inCallerCrate(c, caller) {
				return true
			}
		}
		return false
	}
	// exportCandidates walks the re-exports of one crate root. A module path is
	// only meaningful inside its crate, so another root's `crate::x` re-exports
	// are not this module's.
	var exportCandidates func(string, string, string, map[string]struct{}) []rustScopeSymbol
	exportCandidates = func(module, name, root string, seen map[string]struct{}) []rustScopeSymbol {
		key := module + "::" + name
		if _, ok := seen[key]; ok {
			return nil
		}
		seen[key] = struct{}{}
		if stats != nil {
			stats.ReExportNodesVisited++
		}
		// The recursion is over an in-memory export relation loaded above; this
		// count is the observable proof that traversal is not DB-per-hop.
		out := append([]rustScopeSymbol(nil), byQ[key]...)
		// An item the module declares itself, or imports by name, hides its
		// glob re-exports of the same name, whatever its visibility. Only a
		// function or a struct can be the called value: a trait or enum
		// leaves a glob-imported function visible.
		own := false
		for _, c := range out {
			own = own || (rootOfFile[c.file] == root && (c.kind == "function" || c.kind == "struct"))
		}
		for _, im := range importsByOwner[module] {
			own = own || (!im.glob && im.local == name && rootOfFile[im.file] == root)
		}
		own = own || shadowsGlobs(root, module, name)
		for _, im := range importsByOwner[module] {
			if !im.reexport || rootOfFile[im.file] != root {
				continue
			}
			var reached []rustScopeSymbol
			if im.glob {
				if own {
					continue
				}
				reached = exportCandidates(resolvePath(im.source, module), name, root, seen)
			} else if im.local == name {
				raw := resolvePath(im.source, module)
				parts := strings.Split(raw, "::")
				if len(parts) > 1 {
					reached = exportCandidates(strings.Join(parts[:len(parts)-1], "::"), parts[len(parts)-1], root, seen)
				}
			}
			// Rust never re-exports a private item, and a re-export passes on
			// only what the re-exporting module itself can see: a `pub(super)`
			// item reached from outside its parent module is not imported, so
			// another item of that name answers (rustc: the glob is unused).
			for _, c := range reached {
				if reexportVisible(c, module, root) {
					out = append(out, c)
				}
			}
		}
		return out
	}
	if only == nil {
		if stats != nil {
			stats.BatchInvalidationOps = 1
		}
		if _, err := tx.ExecContext(ctx, `UPDATE edges SET dst_symbol_id=NULL,resolution_strategy='',resolution_confidence='' WHERE repo_id=? AND file_id IN (SELECT id FROM files WHERE repo_id=? AND language='rust') AND dst_symbol_id IS NOT NULL AND resolution_strategy NOT IN ('rust_module_scope','rust_use_scope','rust_associated_function')`, repoID, repoID); err != nil {
			return nil, err
		}
	}
	type rustResolution struct {
		edge, symbol int64
		strategy     string
	}
	resolutions := make([]rustResolution, 0)
	// The selected-edge set is unbounded, so the id fan is batched by the same
	// budget. Every batch is scanned before any resolution is applied, and each
	// edge id appears in exactly one batch, so batching changes nothing about
	// which edges are decided.
	edgeBatches := [][]any{nil}
	filteredEdges := only != nil
	if filteredEdges {
		if len(only) == 0 {
			return map[int64]struct{}{}, nil
		}
		ids := make([]int64, 0, len(only))
		for id := range only {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		var err error
		if edgeBatches, err = sqliteBatchArgs(1, int64SliceToAny(ids)); err != nil {
			return nil, err
		}
	}
	const edgeQuery = `SELECT e.id,e.file_id,e.src_symbol_id,e.dst_name,COALESCE(e.evidence,'') FROM edges e JOIN files f ON f.id=e.file_id WHERE e.repo_id=? AND f.language='rust' AND e.dst_symbol_id IS NULL`
	for _, edgeBatch := range edgeBatches {
		query := edgeQuery
		if filteredEdges {
			query += ` AND e.id IN (` + sqlitePlaceholders(len(edgeBatch)) + `)`
		}
		rows, err := tx.QueryContext(ctx, query, append([]any{repoID}, edgeBatch...)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, file, src int64
			var dst, evidence string
			if err := rows.Scan(&id, &file, &src, &dst, &evidence); err != nil {
				return nil, err
			}
			if only != nil {
				if _, ok := only[id]; !ok {
					continue
				}
			}
			if stats != nil {
				stats.AffectedEdges++
			}
			caller, ok := files[file]
			if !ok {
				continue
			}
			ss := symbols[src]
			// A block around the call declares the path's first name, which
			// shadows every module item of that name.
			if strings.Contains(dst, ".") || evidence == graph.RustCallBlockScopeEvidence {
				continue
			}
			owner := ss.container
			switch {
			case owner == "":
				owner = caller.module
			case ss.qualified != owner+"::"+ss.name:
				// An impl method: its container is the impl's type as written
				// (`S`, `crate::a::S`), not a module path. Paths resolve from
				// the module holding the impl, the prefix the parser put
				// before `type::name`; any other shape names no module.
				if m, ok := strings.CutSuffix(ss.qualified, "::"+ss.container+"::"+ss.name); ok {
					owner = m
				} else {
					owner = "\x00impl"
				}
			}
			path := dst
			strategy := ResolutionStrategyRustModuleScope
			var globCandidates []rustScopeSymbol
			explicit, shadowed := false, false
			var explicitPaths []string
			for _, im := range importsBy[file] {
				if im.owner != owner {
					continue
				}
				if im.glob {
					module := resolvePath(im.source, owner)
					for _, c := range byQ[module+"::"+dst] {
						if stats != nil {
							stats.CandidateRows++
						}
						if eligible(c, caller) {
							globCandidates = append(globCandidates, c)
						}
					}
					continue
				}
				// The same import spelled twice (say under two cfg arms)
				// is one import.
				if p := resolvePath(im.source, owner); im.local == dst && !slices.Contains(explicitPaths, p) {
					explicitPaths = append(explicitPaths, p)
				}
			}
			// Two explicit imports of one name are legal only when they live in
			// different namespaces, so at most one of them is a value. Only a
			// function is certainly that value; anything else fails closed.
			if len(explicitPaths) > 1 {
				ids := map[int64]struct{}{}
				var chosen int64
				for _, p := range explicitPaths {
					for _, c := range byQ[p] {
						if c.kind == "function" && eligible(c, caller) && inCallerCrate(c, caller) {
							ids[c.id] = struct{}{}
							chosen = c.id
						}
					}
				}
				if len(ids) == 1 {
					resolutions = append(resolutions, rustResolution{edge: id, symbol: chosen, strategy: ResolutionStrategyRustUseScope})
				}
				continue
			}
			if len(explicitPaths) == 1 {
				path = explicitPaths[0]
				strategy = ResolutionStrategyRustUseScope
				explicit = true
			}
			// A qualified call whose first segment an explicit `use` binds
			// resolves as the path that import names. An own module or type of
			// that name wins: beside it an import of a type-namespace item would
			// not compile, so the import binds a value or macro. Two imports of
			// the segment (legal in different namespaces, which are not
			// modelled here), one naming no module path, or one whose module
			// or type the caller's module cannot see leave the call unresolved.
			if seg, rest, qualified := strings.Cut(dst, "::"); !explicit && qualified && seg != "" && seg != "crate" && seg != "self" && seg != "super" && !ownTypeItem(owner, seg, caller) {
				var segPaths []string
				for _, im := range importsBy[file] {
					if im.owner != owner || im.glob || im.local != seg {
						continue
					}
					if p := resolvePath(im.source, owner); !slices.Contains(segPaths, p) {
						segPaths = append(segPaths, p)
					}
				}
				if len(segPaths) > 1 || (len(segPaths) == 1 && (segPaths[0] == "" || !importedTypeItem(segPaths[0], owner, caller))) {
					continue
				}
				if len(segPaths) == 1 {
					path = segPaths[0] + "::" + rest
					strategy = ResolutionStrategyRustUseScope
					explicit = true
				}
			}
			if path == dst && strings.Contains(dst, "::") {
				path = resolvePath(dst, owner)
			} else if path == dst {
				path = owner + "::" + dst
			}
			// Rust lets an explicit `use` and an item declared in the module
			// shadow a glob import of the same name, whatever the order of the
			// declarations, but only in the namespace that item lives in. Only a
			// function is certainly the called value: a trait or enum does not
			// shadow a glob-imported function, and a struct is a value only in
			// its tuple or unit form, which the parser does not record, so a
			// struct competing with a glob fails closed. The first segment of a
			// qualified call is resolved in the type namespace, where an own
			// module or type shadows a glob-imported one.
			globCompetes := false
			for _, c := range globCandidates {
				globCompetes = globCompetes || inCallerCrate(c, caller)
			}
			if explicit {
				globCandidates = nil
			} else if path == owner+"::"+dst && len(globCandidates) > 0 {
				own, ownStruct := false, false
				seg, _, qualified := strings.Cut(dst, "::")
				if qualified {
					// An explicit `use` of the first segment was followed above.
					own = ownTypeItem(owner, seg, caller)
				} else {
					for _, c := range byQ[path] {
						if inCallerCrate(c, caller) {
							own = own || c.kind == "function"
							ownStruct = ownStruct || c.kind == "struct"
						}
					}
				}
				if ownStruct && !own {
					continue
				}
				// A const, static or extern-block item of that name hides the
				// glob's function too, and an item macro may declare one, or
				// a module or type shadowing a qualified call's first segment;
				// none is a symbol, so the call is refused, not bound.
				if !own && (valueItems.macro[rustValueKey{file: file, owner: owner}] || (!qualified && valueItems.decl[rustValueKey{file: file, owner: owner, name: dst}])) {
					continue
				}
				if own {
					// An own item also shadows the module's glob re-exports, so
					// the re-export walk below must not reach them either. An
					// own module or type is a different item: its re-exports
					// are exactly what the walk is for.
					globCandidates, shadowed = nil, !qualified
				} else {
					path = ""
					strategy = ResolutionStrategyRustUseScope
				}
			}
			var chosen int64
			var chosenSym rustScopeSymbol
			count := 0
			for _, c := range globCandidates {
				if inCallerCrate(c, caller) {
					count++
					chosen, chosenSym = c.id, c
				}
			}
			for _, c := range byQ[path] {
				if stats != nil {
					stats.CandidateRows++
				}
				if eligible(c, caller) && inCallerCrate(c, caller) {
					count++
					chosen, chosenSym = c.id, c
				}
			}
			if count == 0 && !shadowed {
				parts := strings.Split(path, "::")
				if len(parts) > 1 {
					for _, c := range exportCandidates(strings.Join(parts[:len(parts)-1], "::"), parts[len(parts)-1], rootOfFile[caller.id], map[string]struct{}{}) {
						if stats != nil {
							stats.CandidateRows++
						}
						module := candidateModule(c)
						if eligible(c, caller) && moduleProven(rootOfFile[caller.id], module) && moduleMember(module, c.file, caller.id) {
							count++
							chosen, chosenSym = c.id, c
						}
					}
				}
			}
			if count != 1 {
				continue
			}
			// Only a function is certainly the called value. A struct, trait or
			// enum may share its name with a glob-imported function, which
			// Rust would call instead, so neither a competing glob nor a glob
			// in the module the path names, or in the module a re-export
			// reached, lets it bind.
			if chosenSym.kind != "function" {
				if explicit && globCompetes {
					continue
				}
				if i := strings.LastIndex(path, "::"); i > 0 && moduleHasGlob(path[:i], caller) {
					continue
				}
				if moduleHasGlob(candidateModule(chosenSym), caller) {
					continue
				}
			}
			if strings.Contains(dst, "::") {
				for _, c := range byQ[path] {
					if c.id == chosen && c.kind == "function" && c.container != candidateModule(c) {
						strategy = ResolutionStrategyRustAssociatedFunction
					}
				}
			}
			resolutions = append(resolutions, rustResolution{edge: id, symbol: chosen, strategy: strategy})
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	if len(resolutions) == 0 {
		return map[int64]struct{}{}, nil
	}
	if stats != nil {
		stats.BatchApplyOps = 1
	}
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE rust_scope_resolution(edge_id INTEGER PRIMARY KEY, symbol_id INTEGER NOT NULL, strategy TEXT NOT NULL, confidence TEXT NOT NULL) WITHOUT ROWID`); err != nil {
		return nil, err
	}
	defer tx.ExecContext(ctx, `DROP TABLE rust_scope_resolution`)
	for start := 0; start < len(resolutions); start += 300 {
		end := min(start+300, len(resolutions))
		values := make([]string, 0, end-start)
		args := make([]any, 0, (end-start)*4)
		for _, result := range resolutions[start:end] {
			values = append(values, "(?,?,?,?)")
			args = append(args, result.edge, result.symbol, result.strategy, "high")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rust_scope_resolution(edge_id,symbol_id,strategy,confidence) VALUES `+strings.Join(values, ","), args...); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE edges SET dst_symbol_id=(SELECT symbol_id FROM rust_scope_resolution r WHERE r.edge_id=edges.id), resolution_strategy=(SELECT strategy FROM rust_scope_resolution r WHERE r.edge_id=edges.id), resolution_confidence=(SELECT confidence FROM rust_scope_resolution r WHERE r.edge_id=edges.id) WHERE repo_id=? AND dst_symbol_id IS NULL AND id IN (SELECT edge_id FROM rust_scope_resolution)`, repoID); err != nil {
		return nil, err
	}
	bound := make(map[int64]struct{}, len(resolutions))
	for _, result := range resolutions {
		bound[result.edge] = struct{}{}
	}
	return bound, nil
}

func (s *Store) resolveRustModuleScopeStandalone(ctx context.Context, repoID int64, ids map[int64]struct{}) (map[int64]struct{}, error) {
	return s.resolveRustModuleScopeStandaloneWithStats(ctx, repoID, ids, nil, nil)
}

func (s *Store) resolveRustModuleScopeStandaloneWithStats(ctx context.Context, repoID int64, ids map[int64]struct{}, stats *RustResolutionStats, roots map[string]struct{}) (map[int64]struct{}, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	bound, err := resolveRustModuleScopeWithStats(ctx, tx, repoID, ids, stats, roots)
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return bound, nil
}

// dropRustEdgesOutsideScope removes from stale every Rust edge that the
// crate-scoped pass owns but will not look at again, because its file is not
// covered by the affected crate roots. It is the guard that keeps the
// repo-wide, name-based invalidation from unbinding crates nothing will rebind.
//
// Only the three strategies invalidateRustBindingsForRoots itself clears are
// protected. A Rust edge bound by any other redecidable strategy is not owned
// by that pass, so exempting it would leave it permanently stale instead of
// converging on the unresolved state a fresh index produces.
//
// The query is driven by the stale ids rather than by the Rust edge population,
// so the work is proportional to the invalidation batch and not to the size of
// the repository.
func (s *Store) dropRustEdgesOutsideScope(ctx context.Context, repoID int64, scope map[int64]struct{}, stale map[int64]struct{}) error {
	ids := make([]int64, 0, len(stale))
	for id := range stale {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return sqliteBatchedQuery(ctx, s.db,
		`SELECT e.id,e.file_id FROM edges e JOIN files f ON f.id=e.file_id WHERE e.repo_id=? AND f.language='rust' AND e.resolution_strategy IN ('rust_module_scope','rust_use_scope','rust_associated_function')`,
		` AND e.id IN (%s)`, []any{repoID}, int64SliceToAny(ids), true,
		func(rows *sql.Rows) error {
			var id, file int64
			if err := rows.Scan(&id, &file); err != nil {
				return err
			}
			if _, ok := scope[file]; !ok {
				delete(stale, id)
			}
			return nil
		})
}

// rustPlainIdent reports whether an impl's type is written as one bare
// identifier: no path, generics, reference or other type syntax.
func rustPlainIdent(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r != '_' && !('a' <= r && r <= 'z') && !('A' <= r && r <= 'Z') && !('0' <= r && r <= '9') && r <= 0x7f {
			return false
		}
	}
	return true
}
