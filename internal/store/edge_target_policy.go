package store

// removeOwnedTargets keeps input order while removing targets claimed by a
// language-specific resolver. The caller accounts for resolved/unresolved
// outcomes because ownership and binding are separate facts.
func removeOwnedTargets(targets []edgeTarget, owned func(edgeTarget) bool) []edgeTarget {
	kept := targets[:0]
	for _, target := range targets {
		if !owned(target) {
			kept = append(kept, target)
		}
	}
	return kept
}

// filterGenericBinderTargets applies language-owned vetoes before generic name
// resolution. It keeps policy decisions separate from SQL orchestration.
func filterGenericBinderTargets(targets []edgeTarget, swiftIDs map[int64]struct{}) ([]edgeTarget, int) {
	filtered := targets[:0]
	unresolved := 0
	for _, target := range targets {
		// Hierarchy edges are resolved only by evidence-scoped passes.
		if target.edgeKind == EdgeKindTypeHierarchy || target.edgeKind == EdgeKindMethodOverride {
			continue
		}
		if _, owned := swiftIDs[target.edgeID]; owned {
			continue
		}
		if swiftGenericCallVeto(target.srcLanguage, target.evidence) {
			unresolved++
			continue
		}
		filtered = append(filtered, target)
	}
	return filtered, unresolved
}
