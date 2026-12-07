package indexer

import (
	"context"
	"slices"
	"time"

	"github.com/isink17/codegraph/internal/store"
)

// finalizeFilePresence closes pass 1: it retires files absent from the
// admission result, purges their graphs, and refreshes dependency evidence
// before pass 2 can resolve relationships.
func (i *Indexer) finalizeFilePresence(
	ctx context.Context,
	repoID, scanID int64,
	pathScoped bool,
	existing map[string]store.ExistingFileMeta,
	seenPaths map[string]struct{},
	missingCandidatePaths []string,
	retiredFiles int,
	summary *store.ScanSummary,
	changes *scanChanges,
) error {
	if !pathScoped {
		missingStarted := time.Now()
		missingPaths := make([]string, 0)
		for rel := range existing {
			if _, seen := seenPaths[rel]; !seen {
				missingPaths = append(missingPaths, rel)
			}
		}
		slices.Sort(missingPaths)
		deleted, err := i.store.MarkFilesDeletedBatch(ctx, repoID, scanID, missingPaths)
		if err != nil {
			return err
		}
		summary.MarkMissingMS = time.Since(missingStarted).Milliseconds()
		summary.FilesDeleted = deleted
	}
	if len(missingCandidatePaths) > 0 {
		deleted, err := i.store.MarkFilesDeletedBatch(ctx, repoID, scanID, missingCandidatePaths)
		if err != nil {
			return err
		}
		summary.FilesDeleted += deleted
	}
	if summary.FilesDeleted > 0 {
		// Read deleted names before purge: deletion can change repo-wide uniqueness.
		removed, err := i.store.PreviousSymbolNamesForDeletedInScan(ctx, repoID, scanID)
		if err != nil {
			return err
		}
		changes.addRemovedNames(removed)
		removedPaths, err := i.store.DeletedPathsInScan(ctx, repoID, scanID)
		if err != nil {
			return err
		}
		changes.addRemovedPaths(removedPaths)
		if _, err := i.store.PurgeDeletedFileGraphsForScan(ctx, repoID, scanID); err != nil {
			return err
		}
	}
	if summary.FilesDeleted > 0 || retiredFiles > 0 {
		// Retirement can expose stale type-scope evidence; revalidate before resolve.
		if err := i.store.RevalidateTypeScopeAfterDeletion(ctx, repoID); err != nil {
			return err
		}
	}
	dependencyPaths := changes.paths()
	_, err := i.store.RebuildJVMTypeDependencies(ctx, repoID, dependencyPaths)
	return err
}
