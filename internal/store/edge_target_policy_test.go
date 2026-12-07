package store

import "testing"

func TestFilterGenericBinderTargetsPreservesOwnedAndVetoedPolicy(t *testing.T) {
	targets := []edgeTarget{
		{edgeID: 1, edgeKind: EdgeKindCalls, srcLanguage: "go"},
		{edgeID: 2, edgeKind: EdgeKindCalls, srcLanguage: "swift", evidence: "swift:generic_call"},
		{edgeID: 3, edgeKind: EdgeKindMethodOverride, srcLanguage: "kotlin"},
		{edgeID: 4, edgeKind: EdgeKindCalls, srcLanguage: "swift", evidence: "swift:generic_call"},
		{edgeID: 5, edgeKind: EdgeKindCalls, srcLanguage: "go"},
	}
	filtered, unresolved := filterGenericBinderTargets(targets, map[int64]struct{}{4: {}})
	if unresolved != 1 || len(filtered) != 2 || filtered[0].edgeID != 1 || filtered[1].edgeID != 5 {
		t.Fatalf("filtered=%v unresolved=%d", filtered, unresolved)
	}
}
