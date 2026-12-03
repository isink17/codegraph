package store

import "testing"

func TestKotlinMemberRefusesNonCallableDeclaration(t *testing.T) {
	e := kotlinScopeEdge{file: 1, name: "this.Inner", pkg: "", container: "Outer"}
	owner := kotlinScopeSymbol{id: 1, name: "Outer", qname: "Outer", kind: "class", pkg: "", container: "Outer", language: "kotlin"}
	nested := kotlinScopeSymbol{id: 2, name: "Inner", qname: "Outer.Inner", kind: "class", pkg: "", container: "Outer", language: "kotlin"}

	if got, _ := kotlinMember(owner, "Inner", e, []kotlinScopeSymbol{nested}); got.id != 0 {
		t.Fatalf("non-callable Kotlin declaration resolved as a member: %+v", got)
	}
}

func TestKotlinHierarchyRefusesConflictingExplicitImportsRegardlessOfOrder(t *testing.T) {
	e := kotlinScopeEdge{file: 1, name: "Call", pkg: "demo", srcKind: "class"}
	syms := []kotlinScopeSymbol{
		{id: 1, name: "Call", qname: "a.Call", kind: "interface", pkg: "a", language: "kotlin"},
		{id: 2, name: "Call", qname: "b.Call", kind: "interface", pkg: "b", language: "kotlin"},
	}
	for _, imports := range [][]kotlinScopeImport{
		{{source: "a.Call", local: "Call"}, {source: "b.Call", local: "Call"}},
		{{source: "b.Call", local: "Call"}, {source: "a.Call", local: "Call"}},
	} {
		if got := kotlinHierarchyType("Call", e, syms, imports); got.id != 0 {
			t.Fatalf("conflicting imports resolved as %+v", got)
		}
	}
}
