package store

import "testing"

func TestKotlinTypeIdentityRequiresUniqueLiveProvider(t *testing.T) {
	cases := []struct {
		name        string
		syntax, pkg string
		imports     []kotlinScopeImport
		syms        []kotlinScopeSymbol
		want        string
	}{
		{"explicit unique", "Request", "child", []kotlinScopeImport{{source: "shared.Request", local: "Request"}}, []kotlinScopeSymbol{{qname: "shared.Request", kind: "class", language: "kotlin"}}, "shared.Request"},
		{"explicit duplicate", "Request", "child", []kotlinScopeImport{{source: "shared.Request", local: "Request"}}, []kotlinScopeSymbol{{qname: "shared.Request", kind: "class", language: "kotlin"}, {qname: "shared.Request", kind: "class", language: "kotlin"}}, ""},
		{"conflict first", "Request", "child", []kotlinScopeImport{{source: "a.Request", local: "Request"}, {source: "b.Request", local: "Request"}}, []kotlinScopeSymbol{{qname: "a.Request", kind: "class", language: "kotlin"}, {qname: "b.Request", kind: "class", language: "kotlin"}}, ""},
		{"conflict reversed", "Request", "child", []kotlinScopeImport{{source: "b.Request", local: "Request"}, {source: "a.Request", local: "Request"}}, []kotlinScopeSymbol{{qname: "a.Request", kind: "class", language: "kotlin"}, {qname: "b.Request", kind: "class", language: "kotlin"}}, ""},
		{"default duplicate", "Request", "", nil, []kotlinScopeSymbol{{qname: "Request", kind: "class", language: "kotlin"}, {qname: "Request", kind: "class", language: "kotlin"}}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := kotlinTypeIdentity(tc.syntax, tc.pkg, tc.imports, tc.syms); got != tc.want {
				t.Fatalf("identity=%q want %q", got, tc.want)
			}
		})
	}
}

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
