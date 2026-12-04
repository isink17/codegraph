package store

import (
	"context"
	"database/sql"
	"strings"

	"github.com/isink17/codegraph/internal/graph"
)

type kotlinScopeSymbol struct {
	id, file                                                           int64
	name, qname, container, kind, visibility, signature, pkg, language string
	modifiers, syntaxState, declarationKind, constructorVisibility     string
	constructorParams                                                  int
	paramTypes                                                         []string
	paramStates                                                        []string
	paramOrdinals                                                      []int
	resultType                                                         string
	resultState                                                        string
	resultSeen, invalidEvidence                                        bool
	typeParams                                                         bool
	static                                                             sql.NullInt64
}

type kotlinScopeImport struct {
	source, imported, local string
	wildcard                bool
}

type kotlinScopeEdge struct {
	id, file, src                        int64
	name, kind, evidence, pkg, container string
	srcKind, srcQualified                string
	callArity                            sql.NullInt64
}

// resolveKotlinScope is deliberately source-evidence only. It owns every edge
// from a file with Kotlin scope evidence, including unresolved edges, so the
// generic resolver cannot turn a refused package decision into a global guess.
func resolveKotlinScope(ctx context.Context, q javaQuery, repoID int64, only map[int64]struct{}) (int, error) {
	if _, err := q.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS tmp_kotlin_scope_veto(edge_id INTEGER PRIMARY KEY) WITHOUT ROWID`); err != nil {
		return 0, err
	}
	var edges []kotlinScopeEdge
	if err := sqliteBatchedQuery(ctx, q, `SELECT e.id,e.dst_name,e.edge_kind,e.evidence,e.file_id,e.call_arity,
		e.src_symbol_id,s.kind,s.qualified_name,COALESCE(fs.package_name,''),s.container_name
		FROM edges e JOIN files f ON f.id=e.file_id JOIN symbols s ON s.id=e.src_symbol_id
		JOIN file_scope_evidence fs ON fs.repo_id=e.repo_id AND fs.file_id=e.file_id
		WHERE e.repo_id=? AND f.language='kotlin' AND (e.dst_symbol_id IS NULL OR e.edge_kind IN ('type_hierarchy','method_override'))`, " AND e.id IN (%s)",
		[]any{repoID}, int64SliceToAny(sortedIDs(only)), len(only) > 0,
		func(rows *sql.Rows) error {
			var e kotlinScopeEdge
			if err := rows.Scan(&e.id, &e.name, &e.kind, &e.evidence, &e.file, &e.callArity, &e.src, &e.srcKind, &e.srcQualified, &e.pkg, &e.container); err != nil {
				return err
			}
			edges = append(edges, e)
			return nil
		}); err != nil {
		return 0, err
	}
	if len(edges) == 0 {
		return 0, nil
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM tmp_kotlin_scope_veto`); err != nil {
		return 0, err
	}
	vetoRows := make([][]any, 0, len(edges))
	for _, e := range edges {
		vetoRows = append(vetoRows, []any{e.id})
	}
	if err := sqliteBatchedValuesExec(ctx, q, `INSERT OR IGNORE INTO tmp_kotlin_scope_veto(edge_id) VALUES `, "(?)", nil, vetoRows); err != nil {
		return 0, err
	}
	// Structural Kotlin edges are re-decided as a unit; use the bounded temp
	// table above so large repositories never exceed SQLite's parameter budget.
	if _, err := q.ExecContext(ctx, `UPDATE edges SET dst_symbol_id=NULL,resolution_strategy='',resolution_confidence='' WHERE repo_id=? AND id IN (SELECT edge_id FROM tmp_kotlin_scope_veto)`, repoID); err != nil {
		return 0, err
	}

	fileIDs := map[int64]struct{}{}
	packages := map[string]struct{}{}
	names := map[string]struct{}{}
	for _, e := range edges {
		fileIDs[e.file] = struct{}{}
		packages[e.pkg] = struct{}{}
		if helper, ok := strings.CutPrefix(e.evidence, graph.KotlinOrdinaryLambdaReceiverEvidence); ok && helper != "" {
			names[helper] = struct{}{}
		}
		parts := strings.Split(e.name, ".")
		for _, p := range parts {
			if p != "" {
				names[p] = struct{}{}
				if callName := strings.TrimSuffix(p, "()"); callName != p {
					names[callName] = struct{}{}
				}
			}
		}
		for i := 1; i < len(parts); i++ {
			packages[strings.Join(parts[:i], ".")] = struct{}{}
		}
		for _, part := range strings.Split(e.container, ".") {
			if part != "" {
				names[part] = struct{}{}
			}
		}
	}
	shadowedCalls := map[int64]map[string]struct{}{}
	if err := sqliteBatchedIDQuery(ctx, q, sortedIDs(fileIDs),
		`SELECT file_id,dst_name FROM edges WHERE repo_id=? AND evidence=? AND file_id IN (`, []any{repoID, graph.KotlinCallableShadowEvidence}, func(scan func(...any) error) error {
			var file int64
			var name string
			if err := scan(&file, &name); err != nil {
				return err
			}
			if shadowedCalls[file] == nil {
				shadowedCalls[file] = map[string]struct{}{}
			}
			shadowedCalls[file][name] = struct{}{}
			return nil
		}); err != nil {
		return 0, err
	}
	var candidateFileIDs []int64
	rows, err := q.QueryContext(ctx, `SELECT id FROM files WHERE repo_id=? AND language IN ('java','kotlin') AND is_deleted=0`, repoID)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		candidateFileIDs = append(candidateFileIDs, id)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := sqliteBatchedIDQuery(ctx, q, candidateFileIDs,
		`SELECT source_specifier,imported_name,wildcard FROM scope_import_evidence WHERE repo_id=? AND language='kotlin' AND file_id IN (`,
		[]any{repoID}, func(scan func(...any) error) error {
			var source, name string
			var wildcard int
			if err := scan(&source, &name, &wildcard); err != nil {
				return err
			}
			if name != "" {
				names[name] = struct{}{}
			}
			if wildcard == 0 {
				if dot := strings.LastIndexByte(source, '.'); dot >= 0 {
					source = source[:dot]
				}
			}
			packages[source] = struct{}{}
			return nil
		}); err != nil {
		return 0, err
	}
	// Both the name set and the package set are unbounded, so the candidate load
	// is batched on both axes. Every symbol carries exactly one name and one
	// package, so it is returned by exactly one (name batch, package batch)
	// pair: the union across batches is the unlimited query's result, with no
	// duplicates introduced.
	nameList := sortedKeys(names)
	packageList := sortedKeys(packages)
	var syms []kotlinScopeSymbol
	seenSymbolIDs := map[int64]struct{}{}
	scanSymbol := func(rows *sql.Rows) error {
		var s kotlinScopeSymbol
		if err := rows.Scan(&s.id, &s.file, &s.name, &s.qname, &s.container, &s.kind, &s.visibility, &s.signature, &s.pkg, &s.language, &s.static, &s.modifiers, &s.syntaxState, &s.declarationKind, &s.constructorVisibility, &s.typeParams, &s.constructorParams); err != nil {
			return err
		}
		if _, ok := seenSymbolIDs[s.id]; ok {
			return nil
		}
		seenSymbolIDs[s.id] = struct{}{}
		syms = append(syms, s)
		return nil
	}
	for _, nameChunk := range chunkStrings(nameList, sqliteBatchSize(1, 1)/2) {
		fixed := make([]any, 0, 1+len(nameChunk))
		fixed = append(fixed, repoID)
		for _, n := range nameChunk {
			fixed = append(fixed, n)
		}
		if err := sqliteBatchedQuery(ctx, q, `SELECT s.id,s.file_id,s.name,s.qualified_name,s.container_name,s.kind,s.visibility,s.signature,COALESCE(fs.package_name,''),f.language,s.is_static,
			COALESCE(te.modifiers,''),COALESCE(te.syntax_state,''),COALESCE(te.declaration_kind,''),COALESCE(te.constructor_visibility,'unknown'),COALESCE(te.has_type_parameters,0),COALESCE((SELECT COUNT(*) FROM jvm_callable_type_evidence ce WHERE ce.repo_id=s.repo_id AND ce.symbol_id=s.id AND ce.position='parameter'),0)
		FROM symbols s JOIN files f ON f.id=s.file_id LEFT JOIN file_scope_evidence fs ON fs.repo_id=s.repo_id AND fs.file_id=s.file_id
		LEFT JOIN jvm_type_evidence te ON te.repo_id=s.repo_id AND te.symbol_id=s.id
		WHERE s.repo_id=? AND f.language IN ('java','kotlin') AND f.is_deleted=0 AND s.name IN (`+sqlitePlaceholders(len(nameChunk))+`)`,
			" AND COALESCE(fs.package_name,'') IN (%s)",
			fixed, stringSliceToAny(packageList), true, scanSymbol); err != nil {
			return 0, err
		}
	}
	if err := sqliteBatchedQuery(ctx, q, `SELECT s.id,s.file_id,s.name,s.qualified_name,s.container_name,s.kind,s.visibility,s.signature,COALESCE(fs.package_name,''),f.language,s.is_static,
		COALESCE(te.modifiers,''),COALESCE(te.syntax_state,''),COALESCE(te.declaration_kind,''),COALESCE(te.constructor_visibility,'unknown'),COALESCE(te.has_type_parameters,0),COALESCE((SELECT COUNT(*) FROM jvm_callable_type_evidence ce WHERE ce.repo_id=s.repo_id AND ce.symbol_id=s.id AND ce.position='parameter'),0)
		FROM symbols s JOIN files f ON f.id=s.file_id LEFT JOIN file_scope_evidence fs ON fs.repo_id=s.repo_id AND fs.file_id=s.file_id
		LEFT JOIN jvm_type_evidence te ON te.repo_id=s.repo_id AND te.symbol_id=s.id
		WHERE s.repo_id=? AND f.language IN ('java','kotlin') AND f.is_deleted=0 AND s.kind IN ('class','interface','enum','object')`,
		" AND COALESCE(fs.package_name,'') IN (%s)", []any{repoID}, stringSliceToAny(packageList), true, scanSymbol); err != nil {
		return 0, err
	}
	// Callable type evidence is the authenticated signature source. Do not
	// compare declaration text: imports can make equal spellings different types.
	if err := sqliteBatchedIDQuery(ctx, q, sortedIDs(func() map[int64]struct{} {
		m := map[int64]struct{}{}
		for _, s := range syms {
			m[s.id] = struct{}{}
		}
		return m
	}()),
		`SELECT symbol_id,position,ordinal,syntax,syntax_state FROM jvm_callable_type_evidence WHERE repo_id=? AND symbol_id IN (`, []any{repoID}, func(scan func(...any) error) error {
			var id int64
			var pos, syntax, state string
			var ordinal int
			if err := scan(&id, &pos, &ordinal, &syntax, &state); err != nil {
				return err
			}
			for i := range syms {
				if syms[i].id == id {
					if pos == "parameter" {
						if ordinal < 0 || ordinal > 1024 {
							syms[i].invalidEvidence = true
							continue
						}
						for len(syms[i].paramTypes) <= ordinal {
							syms[i].paramTypes = append(syms[i].paramTypes, "")
							syms[i].paramStates = append(syms[i].paramStates, "")
							syms[i].paramOrdinals = append(syms[i].paramOrdinals, len(syms[i].paramOrdinals))
						}
						syms[i].paramTypes[ordinal], syms[i].paramStates[ordinal] = syntax, state
					} else if pos == "result" {
						if syms[i].resultSeen {
							syms[i].invalidEvidence = true
						}
						syms[i].resultType = syntax
						syms[i].resultState = state
						syms[i].resultSeen = true
						if ordinal != 0 {
							syms[i].resultState = "incomplete"
						}
					}
				}
			}
			return nil
		}); err != nil {
		return 0, err
	}
	imports := map[int64][]kotlinScopeImport{}
	if err := sqliteBatchedIDQuery(ctx, q, candidateFileIDs,
		`SELECT file_id,source_specifier,imported_name,local_name,wildcard FROM scope_import_evidence WHERE repo_id=? AND language='kotlin' AND file_id IN (`,
		[]any{repoID}, func(scan func(...any) error) error {
			var file int64
			var i kotlinScopeImport
			var w int
			if err := scan(&file, &i.source, &i.imported, &i.local, &w); err != nil {
				return err
			}
			i.wildcard = w != 0
			imports[file] = append(imports[file], i)
			return nil
		}); err != nil {
		return 0, err
	}
	res := make([]struct {
		edge, dst      int64
		strategy, kind string
	}, 0)
	hierarchy := map[int64]int64{}
	hierarchyAmbiguous := map[int64]bool{}
	rows, err = q.QueryContext(ctx, `SELECT src_symbol_id,dst_symbol_id FROM edges WHERE repo_id=? AND edge_kind=? AND dst_symbol_id IS NOT NULL AND resolution_confidence='high'`, repoID, EdgeKindTypeHierarchy)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var src, dst int64
		if err := rows.Scan(&src, &dst); err != nil {
			rows.Close()
			return 0, err
		}
		if prior, ok := hierarchy[src]; ok && prior != dst {
			hierarchyAmbiguous[src] = true
		} else {
			hierarchy[src] = dst
		}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	for _, e := range edges {
		var dst kotlinScopeSymbol
		strategy := ""
		kind := e.kind
		if e.kind == EdgeKindTypeHierarchy {
			if e.evidence != "kotlin:source_hierarchy" {
				continue
			}
			typeEdge := e
			if typeEdge.pkg == "" {
				if i := strings.LastIndex(typeEdge.srcQualified, "."); i > 0 {
					typeEdge.pkg = typeEdge.srcQualified[:i]
				}
			}
			candidate := kotlinHierarchyType(e.name, typeEdge, syms, imports[e.file])
			if candidate.id != 0 && (candidate.kind == "class" || candidate.kind == "interface") && (e.srcKind == "class" || e.srcKind == "interface") {
				dst, strategy = candidate, ResolutionStrategyKotlinTypeHierarchy
				if prior, ok := hierarchy[e.src]; ok && prior != candidate.id {
					hierarchyAmbiguous[e.src] = true
				} else {
					hierarchy[e.src] = candidate.id
				}
			}
		} else if e.kind == EdgeKindMethodOverride {
			continue
		} else if e.evidence == graph.KotlinUnprovenThisReceiverEvidence {
			continue
		} else if helper, ok := strings.CutPrefix(e.evidence, graph.KotlinOrdinaryLambdaReceiverEvidence); ok && (kotlinPackageExtension(helper, e.pkg, e.file, syms) || kotlinMemberReceiverLambda(helper, e, syms)) {
			continue
		} else if member, ok := strings.CutPrefix(e.name, "this."); ok {
			dst, strategy = kotlinThisMember(e, member, syms)
		} else if strings.Contains(e.name, ".") {
			parts := strings.Split(e.name, ".")
			member := parts[len(parts)-1]
			qualifier := strings.Join(parts[:len(parts)-1], ".")
			owner := kotlinType(qualifier, e, syms, imports[e.file])
			staticReceiver := false
			if owner.id == 0 {
				owner = kotlinStaticReceiverOwner(qualifier, e, syms, imports, e.file, shadowedCalls)
				staticReceiver = owner.id != 0
				if owner.id != 0 {
					dst = kotlinStaticReceiverMember(owner, member, e, syms, imports)
					if dst.id != 0 {
						strategy = "kotlin_static_receiver"
					}
				}
			}
			if owner.id != 0 {
				if dst.id == 0 && !staticReceiver {
					dst, strategy = kotlinMember(owner, member, e, syms)
				}
				if dst.language == "java" {
					strategy = kotlinOwnerStrategy(owner.qname, qualifier, imports[e.file])
				}
			}
		} else {
			if e.evidence == graph.KotlinCallableShadowEvidence || e.evidence == graph.KotlinUnprovenLambdaParameterEvidence {
				continue
			}
			owner := kotlinType(e.name, e, syms, imports[e.file])
			function, functionStrategy, functionCount := kotlinBare(e, syms, imports[e.file])
			if owner.language == "kotlin" && owner.kind == "class" {
				if functionCount == 0 && kotlinKotlinConstructible(owner, e) && kotlinZeroArgConstruction(e.callArity) {
					dst, strategy, kind = owner, kotlinOwnerStrategy(owner.qname, e.name, imports[e.file]), "constructs"
				}
			} else if owner.language == "java" && kotlinJavaConstructible(owner, e, syms) {
				dst, strategy = owner, kotlinOwnerStrategy(owner.qname, e.name, imports[e.file])
			} else {
				dst, strategy = function, functionStrategy
			}
		}
		if dst.id != 0 {
			res = append(res, struct {
				edge, dst      int64
				strategy, kind string
			}{e.id, dst.id, strategy, kind})
		}
	}
	byID := make(map[int64]kotlinScopeSymbol, len(syms))
	for _, s := range syms {
		byID[s.id] = s
	}
	overrideImports := map[int64][]kotlinScopeImport{}
	allSymbolFiles := map[int64]struct{}{}
	for _, s := range syms {
		allSymbolFiles[s.file] = struct{}{}
	}
	if err := sqliteBatchedIDQuery(ctx, q, sortedIDs(allSymbolFiles),
		`SELECT file_id,source_specifier,imported_name,local_name,wildcard FROM scope_import_evidence WHERE repo_id=? AND language='kotlin' AND file_id IN (`, []any{repoID}, func(scan func(...any) error) error {
			var file int64
			var i kotlinScopeImport
			var wildcard int
			if err := scan(&file, &i.source, &i.imported, &i.local, &wildcard); err != nil {
				return err
			}
			i.wildcard = wildcard != 0
			overrideImports[file] = append(overrideImports[file], i)
			return nil
		}); err != nil {
		return 0, err
	}
	for _, e := range edges {
		if e.kind != EdgeKindMethodOverride || e.evidence != "kotlin:source_override" {
			continue
		}
		source, ok := byID[e.src]
		if !ok || source.kind != "function" || source.signature == "" || source.syntaxState != "known" || source.typeParams || source.container == source.pkg || source.resultState != "known" || len(source.paramTypes) != len(source.paramStates) || !kotlinParameterOrdinalsComplete(source) {
			continue
		}
		ownerName := source.qname[:strings.LastIndex(source.qname, ".")]
		var owner kotlinScopeSymbol
		for _, s := range syms {
			if s.qname == ownerName {
				if owner.id != 0 {
					owner = kotlinScopeSymbol{}
					break
				}
				owner = s
			}
		}
		parentID, ok := hierarchy[owner.id]
		if hierarchyAmbiguous[owner.id] {
			continue
		}
		parent := byID[parentID]
		if !ok || parent.id == 0 {
			continue
		}
		var matches []kotlinScopeSymbol
		for _, s := range syms {
			if s.language == "kotlin" && s.kind == "function" && s.qname == parent.qname+"."+e.name && kotlinInterfaceOwner(parent) && source.visibility == "public" && s.visibility == "public" && kotlinOverrideCompatible(source, s, overrideImports, syms) {
				matches = append(matches, s)
			}
		}
		if len(matches) == 1 {
			res = append(res, struct {
				edge, dst      int64
				strategy, kind string
			}{e.id, matches[0].id, ResolutionStrategyKotlinMethodOverride, EdgeKindMethodOverride})
		}
	}
	if len(res) == 0 {
		return 0, nil
	}
	resRows := make([][]any, 0, len(res))
	for _, r := range res {
		resRows = append(resRows, []any{r.edge, r.dst, r.strategy, r.kind})
	}
	if _, err := q.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS tmp_kotlin_scope_resolution(edge_id INTEGER PRIMARY KEY,dst_symbol_id INTEGER NOT NULL,strategy TEXT NOT NULL,edge_kind TEXT NOT NULL) WITHOUT ROWID`); err != nil {
		return 0, err
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM tmp_kotlin_scope_resolution`); err != nil {
		return 0, err
	}
	if err := sqliteBatchedValuesExec(ctx, q, `INSERT INTO tmp_kotlin_scope_resolution(edge_id,dst_symbol_id,strategy,edge_kind) VALUES `, "(?,?,?,?)", nil, resRows); err != nil {
		return 0, err
	}
	_, err = q.ExecContext(ctx, `UPDATE edges SET dst_symbol_id=(SELECT dst_symbol_id FROM tmp_kotlin_scope_resolution WHERE edge_id=edges.id),resolution_strategy=(SELECT strategy FROM tmp_kotlin_scope_resolution WHERE edge_id=edges.id),edge_kind=(SELECT edge_kind FROM tmp_kotlin_scope_resolution WHERE edge_id=edges.id),resolution_confidence='high' WHERE id IN (SELECT edge_id FROM tmp_kotlin_scope_resolution)`)
	return len(res), err
}

func kotlinStaticReceiverOwner(qualifier string, e kotlinScopeEdge, syms []kotlinScopeSymbol, imports map[int64][]kotlinScopeImport, consumerFile int64, shadowedCalls map[int64]map[string]struct{}) kotlinScopeSymbol {
	if !strings.HasSuffix(qualifier, "()") {
		return kotlinScopeSymbol{}
	}
	name := strings.TrimSuffix(qualifier, "()")
	if _, ok := shadowedCalls[consumerFile][name]; ok {
		return kotlinScopeSymbol{}
	}
	for _, imp := range imports[consumerFile] {
		if !imp.wildcard && imp.local == name && imp.source != e.pkg+"."+name {
			return kotlinScopeSymbol{}
		}
		if imp.wildcard {
			for _, s := range syms {
				if s.qname == imp.source+"."+name && s.kind == "function" && kotlinVisible(s, e) {
					return kotlinScopeSymbol{}
				}
			}
		}
	}
	for _, s := range syms {
		if s.language == "kotlin" && s.kind == "function" && s.name == name && s.container != s.pkg && kotlinVisible(s, e) {
			return kotlinScopeSymbol{}
		}
	}
	var calls []kotlinScopeSymbol
	for _, s := range syms {
		if s.language == "kotlin" && s.kind == "function" && s.name == name && s.pkg == e.pkg && s.container == s.pkg && s.visibility == "public" && kotlinVisible(s, e) {
			calls = append(calls, s)
		}
	}
	if len(calls) != 1 {
		return kotlinScopeSymbol{}
	}
	call := calls[0]
	if call.invalidEvidence || call.syntaxState != "known" || call.typeParams || call.resultState != "known" || !kotlinCallableShape(call.name, call.signature) || !kotlinParameterOrdinalsComplete(call) || len(call.paramTypes) != 0 {
		return kotlinScopeSymbol{}
	}
	identity := kotlinTypeIdentity(call.resultType, call.pkg, imports[call.file], syms)
	if identity == "" {
		return kotlinScopeSymbol{}
	}
	for _, s := range syms {
		if s.qname == identity && kotlinTypeEligible(s) && kotlinVisible(s, e) {
			return s
		}
	}
	return kotlinScopeSymbol{}
}

func kotlinStaticReceiverMember(owner kotlinScopeSymbol, name string, e kotlinScopeEdge, syms []kotlinScopeSymbol, imports map[int64][]kotlinScopeImport) kotlinScopeSymbol {
	if owner.language != "kotlin" || owner.kind != "interface" {
		return kotlinScopeSymbol{}
	}
	if !e.callArity.Valid || e.callArity.Int64 != 0 {
		return kotlinScopeSymbol{}
	}
	var matches []kotlinScopeSymbol
	for _, s := range syms {
		if s.language == "kotlin" && s.kind == "function" && s.qname == owner.qname+"."+name && s.visibility == "public" && kotlinVisible(s, e) {
			matches = append(matches, s)
		}
	}
	if len(matches) != 1 {
		return kotlinScopeSymbol{}
	}
	target := matches[0]
	if target.invalidEvidence || target.syntaxState != "known" || target.typeParams || target.resultState != "known" || !kotlinCallableShape(target.name, target.signature) || !kotlinParameterOrdinalsComplete(target) || len(target.paramTypes) != 0 || kotlinTypeIdentity(target.resultType, target.pkg, imports[target.file], syms) == "" {
		return kotlinScopeSymbol{}
	}
	return target
}

func kotlinOverrideCompatible(child, parent kotlinScopeSymbol, imports map[int64][]kotlinScopeImport, syms []kotlinScopeSymbol) bool {
	if child.syntaxState != "known" || parent.syntaxState != "known" || child.visibility != parent.visibility ||
		kotlinHasModifier(child.modifiers, "abstract") || kotlinHasModifier(child.modifiers, "open") ||
		child.typeParams || parent.typeParams || child.invalidEvidence || parent.invalidEvidence || child.container == child.pkg || parent.container == parent.pkg || child.resultState != "known" || parent.resultState != "known" || len(child.paramTypes) != len(parent.paramTypes) || len(child.paramStates) != len(child.paramTypes) || len(parent.paramStates) != len(parent.paramTypes) || !kotlinParameterOrdinalsComplete(child) || !kotlinParameterOrdinalsComplete(parent) {
		return false
	}
	// JVM callable shape is part of override identity. Unsupported suspend and
	// vararg shapes must not bind through equal source type identities.
	if strings.Contains(child.signature, "suspend ") || strings.Contains(parent.signature, "suspend ") ||
		strings.Contains(child.signature, "vararg ") || strings.Contains(parent.signature, "vararg ") {
		return false
	}
	for i := range child.paramTypes {
		if child.paramStates[i] != "known" || parent.paramStates[i] != "known" || kotlinTypeIdentity(child.paramTypes[i], child.pkg, imports[child.file], syms) != kotlinTypeIdentity(parent.paramTypes[i], parent.pkg, imports[parent.file], syms) || kotlinTypeIdentity(child.paramTypes[i], child.pkg, imports[child.file], syms) == "" {
			return false
		}
	}
	return kotlinTypeIdentity(child.resultType, child.pkg, imports[child.file], syms) != "" && kotlinTypeIdentity(child.resultType, child.pkg, imports[child.file], syms) == kotlinTypeIdentity(parent.resultType, parent.pkg, imports[parent.file], syms)
}

func kotlinInterfaceOwner(owner kotlinScopeSymbol) bool {
	return owner.language == "kotlin" && (owner.kind == "interface" || (owner.kind == "class" && owner.declarationKind == "interface"))
}

func kotlinParameterOrdinalsComplete(s kotlinScopeSymbol) bool {
	if len(s.paramOrdinals) != len(s.paramTypes) {
		return false
	}
	for i, ordinal := range s.paramOrdinals {
		if ordinal != i {
			return false
		}
	}
	return true
}

func kotlinTypeIdentity(syntax, pkg string, imports []kotlinScopeImport, syms []kotlinScopeSymbol) string {
	t := strings.TrimSpace(strings.ReplaceAll(syntax, " ", ""))
	if t == "" || strings.ContainsAny(t, "<>?()[]") {
		return ""
	}
	wildcard := false
	var explicit []string
	for _, i := range imports {
		if i.wildcard {
			wildcard = true
			continue
		}
		if !i.wildcard && i.local == t {
			explicit = append(explicit, i.source)
		}
	}
	if len(explicit) > 0 {
		if len(jvmUniqueSorted(explicit)) != 1 {
			return ""
		}
		return kotlinUniqueLiveType(explicit[0], syms)
	}
	if wildcard {
		return ""
	}
	if strings.Contains(t, ".") {
		return kotlinUniqueLiveType(t, syms)
	}
	if pkg == "" {
		return kotlinUniqueLiveType(t, syms)
	}
	qname := pkg + "." + t
	return kotlinUniqueLiveType(qname, syms)
}

func kotlinUniqueLiveType(qname string, syms []kotlinScopeSymbol) string {
	count := 0
	for _, s := range syms {
		if s.qname == qname && kotlinTypeEligible(s) {
			count++
		}
	}
	if count == 1 {
		return qname
	}
	return ""
}

func kotlinKotlinConstructible(s kotlinScopeSymbol, e kotlinScopeEdge) bool {
	return s.language == "kotlin" && s.kind == "class" && s.declarationKind == "class" && s.syntaxState == "known" && s.constructorParams == 0 &&
		s.constructorVisibility == "public" && !kotlinHasModifier(s.modifiers, "abstract") && !kotlinHasModifier(s.modifiers, "sealed") && !kotlinHasModifier(s.modifiers, "interface") && !kotlinHasModifier(s.modifiers, "enum") && !kotlinHasModifier(s.modifiers, "inner") && kotlinVisible(s, e)
}

func kotlinHasModifier(modifiers, want string) bool {
	for _, modifier := range strings.Fields(modifiers) {
		if modifier == want {
			return true
		}
	}
	return false
}

func kotlinZeroArgConstruction(arity sql.NullInt64) bool {
	return arity.Valid && arity.Int64 == 0
}

func kotlinPackageExtension(name, pkg string, callerFile int64, syms []kotlinScopeSymbol) bool {
	for _, s := range syms {
		if s.language == "kotlin" && s.pkg == pkg && s.container == pkg && s.name == name && kotlinExtension(s) && kotlinVisible(s, kotlinScopeEdge{file: callerFile, pkg: pkg}) {
			return true
		}
	}
	return false
}

func kotlinMemberReceiverLambda(name string, e kotlinScopeEdge, syms []kotlinScopeSymbol) bool {
	for _, s := range syms {
		signature := strings.Join(strings.Fields(s.signature), "")
		if s.language == "kotlin" && s.kind == "function" && s.container != s.pkg && s.name == name && strings.Contains(signature, ".()") && kotlinVisible(s, e) {
			return true
		}
	}
	return false
}

func kotlinThisMember(e kotlinScopeEdge, name string, syms []kotlinScopeSymbol) (kotlinScopeSymbol, string) {
	ownerName := kotlinJoin(e.pkg, e.container)
	var owners []kotlinScopeSymbol
	for _, s := range syms {
		if s.language == "kotlin" && s.qname == ownerName && kotlinTypeEligible(s) && kotlinVisible(s, e) {
			owners = append(owners, s)
		}
	}
	owner := kotlinUnique(owners)
	if owner.id == 0 {
		return kotlinScopeSymbol{}, ""
	}
	return kotlinMember(owner, name, e, syms)
}

func kotlinType(name string, e kotlinScopeEdge, syms []kotlinScopeSymbol, imports []kotlinScopeImport) kotlinScopeSymbol {
	var c []kotlinScopeSymbol
	for _, s := range syms {
		if !kotlinTypeEligible(s) {
			continue
		}
		if s.qname == name || s.qname == kotlinJoin(e.pkg, name) {
			if kotlinVisible(s, e) {
				c = append(c, s)
			}
		}
	}
	for _, i := range imports {
		if i.wildcard {
			for _, s := range syms {
				if s.qname == i.source+"."+name && kotlinVisible(s, e) {
					c = append(c, s)
				}
			}
			continue
		}
		if i.local == name {
			for _, s := range syms {
				if s.qname == i.source && kotlinVisible(s, e) {
					c = append(c, s)
				}
			}
		}
	}
	return kotlinUnique(c)
}

// kotlinHierarchyType is stricter than ordinary Kotlin call lookup: an
// explicit type import owns the spelling, even when its provider is absent.
// Falling back to same-package candidates would silently bind a different
// declaration.
func kotlinHierarchyType(name string, e kotlinScopeEdge, syms []kotlinScopeSymbol, imports []kotlinScopeImport) kotlinScopeSymbol {
	var explicit string
	for _, imp := range imports {
		if imp.wildcard || imp.local != name {
			continue
		}
		if explicit != "" && explicit != imp.source {
			return kotlinScopeSymbol{}
		}
		explicit = imp.source
	}
	if explicit != "" {
		var matches []kotlinScopeSymbol
		for _, s := range syms {
			if s.qname == explicit && kotlinTypeEligible(s) && kotlinVisible(s, e) {
				matches = append(matches, s)
			}
		}
		return kotlinUnique(matches)
	}
	return kotlinType(name, e, syms, imports)
}

func kotlinBare(e kotlinScopeEdge, syms []kotlinScopeSymbol, imports []kotlinScopeImport) (kotlinScopeSymbol, string, int) {
	var c []kotlinScopeSymbol
	strategy := "kotlin_package_scope"
	for _, s := range syms {
		if s.language == "kotlin" && s.name == e.name && s.kind == "function" && s.pkg == e.pkg && s.container == e.pkg && kotlinVisible(s, e) && !kotlinExtension(s) {
			c = append(c, s)
		}
	}
	if e.container != "" {
		owner := kotlinJoin(e.pkg, e.container)
		for _, s := range syms {
			if s.language == "kotlin" && s.name == e.name && s.kind == "function" && s.qname == owner+"."+e.name && kotlinVisible(s, e) && !kotlinExtension(s) {
				c = append(c, s)
			}
		}
	}
	for _, i := range imports {
		if i.wildcard {
			for _, s := range syms {
				if s.language == "kotlin" && s.qname == i.source+"."+e.name && s.kind == "function" && kotlinVisible(s, e) && !kotlinExtension(s) {
					c = append(c, s)
				}
			}
			strategy = "kotlin_import_scope"
			continue
		}
		if i.local == e.name {
			for _, s := range syms {
				if s.language == "kotlin" && s.qname == i.source && s.kind == "function" && kotlinVisible(s, e) && !kotlinExtension(s) {
					c = append(c, s)
				}
			}
			strategy = "kotlin_import_scope"
		}
	}
	return kotlinUnique(c), strategy, len(c)
}

func kotlinMember(owner kotlinScopeSymbol, name string, e kotlinScopeEdge, syms []kotlinScopeSymbol) (kotlinScopeSymbol, string) {
	var c []kotlinScopeSymbol
	if owner.language == "java" {
		for _, s := range syms {
			if s.language == "java" && s.name == name && s.kind == "function" && s.qname == owner.qname+"."+name && s.static.Valid && s.static.Int64 != 0 && kotlinVisible(s, e) {
				c = append(c, s)
			}
		}
		if len(c) != 1 {
			return kotlinScopeSymbol{}, ""
		}
		return c[0], "kotlin_package_scope"
	}
	for _, s := range syms {
		if s.name == name && s.kind == "function" && s.pkg == owner.pkg && s.container == strings.TrimPrefix(owner.qname, owner.pkg+".") && kotlinVisible(s, e) && !kotlinExtension(s) {
			c = append(c, s)
		}
	}
	if len(c) != 1 {
		return kotlinScopeSymbol{}, ""
	}
	return c[0], "kotlin_package_scope"
}
func kotlinTypeEligible(s kotlinScopeSymbol) bool {
	if s.language == "java" {
		return s.kind == "type" && s.container == s.pkg
	}
	return s.kind == "class" || s.kind == "interface" || s.kind == "object" || s.kind == "enum"
}

// kotlinJavaConstructible preserves Kotlin's constructor-as-type identity
// without guessing an overload. An absent Java constructor symbol may be the
// implicit default constructor, but when source facts do contain constructors,
// at least one must be visible to this Kotlin caller.
func kotlinJavaConstructible(owner kotlinScopeSymbol, e kotlinScopeEdge, syms []kotlinScopeSymbol) bool {
	seen := false
	for _, s := range syms {
		if s.language != "java" || s.kind != "constructor" || !strings.HasPrefix(s.qname, owner.qname+".") {
			continue
		}
		seen = true
		if kotlinVisible(s, e) {
			return true
		}
	}
	return !seen
}

func kotlinOwnerStrategy(owner, local string, imports []kotlinScopeImport) string {
	if strings.Contains(local, ".") {
		return "kotlin_package_scope"
	}
	for _, i := range imports {
		if i.wildcard && strings.HasPrefix(owner, i.source+".") || !i.wildcard && i.local == local {
			return "kotlin_import_scope"
		}
	}
	return "kotlin_package_scope"
}
func kotlinUnique(c []kotlinScopeSymbol) kotlinScopeSymbol {
	if len(c) != 1 {
		return kotlinScopeSymbol{}
	}
	return c[0]
}
func kotlinJoin(a, b string) string {
	if a == "" {
		return b
	}
	return a + "." + b
}
func kotlinExtension(s kotlinScopeSymbol) bool {
	return kotlinExtensionSignature(s.name, s.signature)
}

func kotlinExtensionSignature(name, signature string) bool {
	return strings.Contains(strings.TrimSpace(signature), "."+name+"(")
}
func kotlinVisible(s kotlinScopeSymbol, e kotlinScopeEdge) bool {
	if s.language == "java" {
		switch s.visibility {
		case "private":
			return false
		case "package", "protected":
			return s.pkg == e.pkg
		default:
			return true
		}
	}
	switch s.visibility {
	case "private":
		return s.file == e.file
	case "protected":
		return s.file == e.file || s.container == e.container
	case "internal", "public", "":
		return true
	}
	return false
}
