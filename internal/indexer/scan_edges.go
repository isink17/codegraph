package indexer

import (
	"context"
	"time"

	"github.com/isink17/codegraph/internal/store"
)

// resolveScanEdges performs the relationship pass that binds ordinary edges
// and records resolver-policy provenance. Cross-language and test-link passes
// follow separately because they have different completeness rules.
func (i *Indexer) resolveScanEdges(
	ctx context.Context,
	repoID int64,
	changes *scanChanges,
	semanticTransition, repairGraph, incrementalResolve bool,
	policyStale []string,
	resolveStart time.Time,
	summary *store.ScanSummary,
) (bool, error) {
	repoWideResolve := false
	// Deletion-only scans must dispatch removed names even with no changed path.
	if len(changes.changedPaths) == 0 && len(changes.removedNames) == 0 && !semanticTransition && !repairGraph {
		summary.ResolveMS = 0
		summary.ResolveMode = "none"
	} else if incrementalResolve && !semanticTransition {
		changedPaths, names := changes.pathsAndNames()
		var stats store.ResolveEdgesForNamesStats
		if len(names) > 0 {
			crossStart := time.Now()
			var err error
			stats, err = i.store.ResolveEdgesForPathsAndNames(ctx, repoID, changedPaths, names)
			if err != nil {
				return false, err
			}
			summary.ResolveMode = "paths+names"
			summary.ResolveCrossFileMS = time.Since(crossStart).Milliseconds()
		} else {
			if _, err := i.store.ResolveEdgesForPathsAndNames(ctx, repoID, changedPaths, nil); err != nil {
				return false, err
			}
			summary.ResolveMode = "paths"
		}
		if stats != (store.ResolveEdgesForNamesStats{}) {
			summary.ResolveCrossFile = &stats
			summary.ResolveCrossFileTargets = stats.TargetsSelected
		}
	} else {
		if _, err := i.store.ResolveEdgesRecordingPolicies(ctx, repoID, policyStale); err != nil {
			return false, err
		}
		summary.ResolveMode = "repo"
		repoWideResolve = true
	}
	if len(policyStale) > 0 {
		if !repoWideResolve {
			policyStart := time.Now()
			err := i.store.RedecideResolverPolicies(ctx, repoID, policyStale)
			if summary.ResolveMode == "none" {
				summary.ResolveMode = "resolver_policy"
			} else {
				summary.ResolveMode += "+resolver_policy"
			}
			if err != nil {
				return false, err
			}
			summary.ResolverPolicyMS = time.Since(policyStart).Milliseconds()
			summary.ResolveMS = time.Since(resolveStart).Milliseconds()
		}
		summary.ResolverPolicyLanguages = policyStale
	}
	return repoWideResolve, nil
}
