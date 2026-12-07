package store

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
