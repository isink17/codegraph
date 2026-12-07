package store

import (
	"context"
	"database/sql"
)

// scopedFileIDs batches the common file-scope evidence probe used before
// language-owned resolvers run. Keeping the probe here makes its SQL and
// connection behavior identical for Java and Kotlin.
func scopedFileIDs(ctx context.Context, db *sql.DB, repoID int64, language string, fileIDs map[int64]struct{}) (map[int64]struct{}, error) {
	seen := make(map[int64]struct{})
	if len(fileIDs) == 0 {
		return seen, nil
	}
	ids := sortedIDs(fileIDs)
	query := `SELECT file_id FROM file_scope_evidence WHERE repo_id=? AND language=? AND file_id IN (`
	if err := sqliteBatchedIDQuery(ctx, db, ids, query, []any{repoID, language}, func(scan func(...any) error) error {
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
