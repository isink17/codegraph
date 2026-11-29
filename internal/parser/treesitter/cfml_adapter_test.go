//go:build cgo

package treesitter

import (
	"context"
	"testing"
)

func TestCFMLAdapterExtractsMixedSyntaxEvidence(t *testing.T) {
	source := `<cfcomponent>
<cffunction name="render"><cfreturn "ok"></cffunction>
<cfinclude template="shared.cfm">
<cfset helper("x")>
<cfscript>
function helper(value) { return value; }
helper("x");
</cfscript>
</cfcomponent>`
	parsed, err := NewCFML().Parse(context.Background(), "sample.cfm", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Symbols) == 0 {
		t.Fatalf("symbols = %+v", parsed.Symbols)
	}
	if len(parsed.References) == 0 {
		t.Fatalf("references = %+v", parsed.References)
	}
	if got := NewCFML().Profile(); got.ID != "treesitter:cfml:v1" || got.EmitsCallEdges {
		t.Fatalf("profile = %+v", got)
	}
}
