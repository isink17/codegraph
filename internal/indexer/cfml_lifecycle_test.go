//go:build cgo

package indexer

import "testing"

func TestCFMLImportLifecycleAndFreshParity(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"sample.cfm": `<cffunction name="render"></cffunction><cfinclude template="shared.cfm">`,
	})
	imports, err := r.store.AllImports(r.ctx, r.repoID)
	if err != nil {
		t.Fatal(err)
	}
	if got := imports["sample.cfm"]; len(got) != 1 || got[0] != "shared.cfm" {
		t.Fatalf("imports = %#v, want [shared.cfm]", got)
	}
	r.assertFreshParity(t, "fresh")

	r.write(t, "sample.cfm", `<cffunction name="render"></cffunction><cfinclude template="replacement.cfm">`)
	r.update(t, "sample.cfm")
	imports, err = r.store.AllImports(r.ctx, r.repoID)
	if err != nil {
		t.Fatal(err)
	}
	if got := imports["sample.cfm"]; len(got) != 1 || got[0] != "replacement.cfm" {
		t.Fatalf("updated imports = %#v, want [replacement.cfm]", got)
	}
	r.assertFreshParity(t, "incremental")
}
