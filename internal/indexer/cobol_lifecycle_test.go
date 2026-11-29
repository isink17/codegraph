//go:build cgo

package indexer

import "testing"

func TestCOBOLImportLifecycleAndFreshParity(t *testing.T) {
	r := newLifecycleRepo(t, tree{
		"sample.cob": "       identification division.\n       program-id. sample.\n       procedure division.\n       copy COMMON.\n       perform MAIN-PARA.\n       MAIN-PARA.\n           stop run.\n",
	})
	imports, err := r.store.AllImports(r.ctx, r.repoID)
	if err != nil {
		t.Fatal(err)
	}
	if got := imports["sample.cob"]; len(got) != 1 || got[0] != "COMMON" {
		t.Fatalf("imports = %#v, want [COMMON]", got)
	}
	r.assertFreshParity(t, "fresh")

	r.write(t, "sample.cob", "       identification division.\n       program-id. sample.\n       procedure division.\n       copy REPLACED.\n       MAIN-PARA.\n           stop run.\n")
	r.update(t, "sample.cob")
	imports, err = r.store.AllImports(r.ctx, r.repoID)
	if err != nil {
		t.Fatal(err)
	}
	if got := imports["sample.cob"]; len(got) != 1 || got[0] != "REPLACED" {
		t.Fatalf("updated imports = %#v, want [REPLACED]", got)
	}
	r.assertFreshParity(t, "incremental import replacement")
}
