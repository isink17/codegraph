package store

import (
	"context"
	"database/sql"

	"github.com/isink17/codegraph/internal/graph"
)

// insertParsedFileScopeEvidence persists file identity and Rust lexical scope
// facts in the caller's transaction. Resolution consumes these facts later.
func insertParsedFileScopeEvidence(ctx context.Context, tx *sql.Tx, repoID, fileID int64, parsed graph.ParsedFile, stats *WriteStats) error {
	scopeRow := parsed.Language == "java" || parsed.Language == "kotlin" || parsed.Scope.Package != "" || parsed.Scope.ModulePath != "" || parsed.Scope.TerraformComplete
	if parsed.Language == "lua" {
		// A Lua row means exactly the debug-free proof luaDebugReachableSQL reads.
		scopeRow = parsed.Scope.LuaDebugFree
	}
	if scopeRow {
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_scope_evidence(repo_id, file_id, language, package_name, module_path, jvm_facade_class, jvm_facade_explicit, jvm_multifile) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`, repoID, fileID, parsed.Language, parsed.Scope.Package, parsed.Scope.ModulePath, parsed.Scope.JVMFacade.Class, boolInt(parsed.Scope.JVMFacade.Explicit), boolInt(parsed.Scope.JVMFacade.Multifile)); err != nil {
			return err
		}
	}
	if len(parsed.Scope.Modules) > 0 {
		args := make([]any, 0, len(parsed.Scope.Modules)*7)
		for _, module := range parsed.Scope.Modules {
			args = append(args, repoID, fileID, module.OwnerModule, module.Name, module.ExternalPath, boolInt(module.Inline), module.Visibility)
		}
		if err := execBatchInsert(ctx, tx, "rust_module_evidence", "repo_id, file_id, owner_module, module_name, external_path, is_inline, visibility", 7, args, stats); err != nil {
			return err
		}
	}
	if len(parsed.Scope.RustValueItems) > 0 {
		args := make([]any, 0, len(parsed.Scope.RustValueItems)*5)
		for _, item := range parsed.Scope.RustValueItems {
			args = append(args, repoID, fileID, item.OwnerModule, item.Name, item.Kind)
		}
		if err := execBatchInsert(ctx, tx, "rust_value_item_evidence", "repo_id, file_id, owner_module, name, kind", 5, args, stats); err != nil {
			return err
		}
	}
	return nil
}

// insertParsedFileImports persists parser import facts in the caller's
// transaction. Resolution happens later, after the complete scan graph exists.
func insertParsedFileImports(ctx context.Context, tx *sql.Tx, repoID, fileID int64, imports []string, stats *WriteStats) error {
	if len(imports) == 0 {
		return nil
	}
	args := make([]any, 0, min(len(imports), sqliteImportValuesBatchRows)*3)
	for _, imp := range imports {
		args = append(args, repoID, fileID, imp)
		if len(args) >= sqliteImportValuesBatchRows*3 {
			if err := execImportsInsert(ctx, tx, args, stats); err != nil {
				return err
			}
			args = args[:0]
		}
	}
	if len(args) > 0 {
		return execImportsInsert(ctx, tx, args, stats)
	}
	return nil
}
