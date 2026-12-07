package store

import "testing"

func TestFilterGenericBinderTargetsPreservesOwnedAndVetoedPolicy(t *testing.T) {
	targets := []edgeTarget{
		{edgeID: 1, edgeKind: EdgeKindCalls, srcLanguage: "go"},
		{edgeID: 2, edgeKind: EdgeKindTypeHierarchy, srcLanguage: "kotlin"},
		{edgeID: 3, edgeKind: EdgeKindCalls, srcLanguage: "swift"},
	}
	filtered, unresolved := filterGenericBinderTargets(targets, map[int64]struct{}{3: {}})
	if unresolved != 0 || len(filtered) != 1 || filtered[0].edgeID != 1 {
		t.Fatalf("filtered=%v unresolved=%d", filtered, unresolved)
	}
}
