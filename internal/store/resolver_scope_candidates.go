package store

import (
	"context"
	"database/sql"
)

// scopedFileIDs batches the file-scope evidence probe used before
// language-owned resolvers run. Java historically matched repository/file
// scope without a language predicate; preserve that fail-closed behavior.
func scopedFileIDs(ctx context.Context, db *sql.DB, repoID int64, language string, fileIDs map[int64]struct{}) (map[int64]struct{}, error) {
	seen := make(map[int64]struct{})
	if len(fileIDs) == 0 {
		return seen, nil
	}
	ids := sortedIDs(fileIDs)
	query := `SELECT file_id FROM file_scope_evidence WHERE repo_id=? AND file_id IN (`
	args := []any{repoID}
	if language == "kotlin" {
		query = `SELECT file_id FROM file_scope_evidence WHERE repo_id=? AND language='kotlin' AND file_id IN (`
	}
	if err := sqliteBatchedIDQuery(ctx, db, ids, query, args, func(scan func(...any) error) error {
		var id int64
		if err := scan(&id); err != nil {
			return err
		}
		seen[id] = struct{}{}
		return nil
	}); err != nil {
		return nil, err
	}
	return seen, nil
}
