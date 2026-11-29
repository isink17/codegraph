//go:build cgo

package indexer

import (
	"testing"

	"github.com/isink17/codegraph/internal/store"
)

func TestPascalImportsPersistAcrossLifecycleAndUpdates(t *testing.T) {
	files := tree{
		"src/sample.pas": "unit Sample; interface uses SysUtils, Classes; implementation end.",
	}
	r := newLifecycleRepo(t, files)
	assertImports := func(step string, want []string) {
		t.Helper()
		imports, err := r.store.AllImports(r.ctx, r.repoID)
		if err != nil {
			t.Fatalf("%s: all imports: %v", step, err)
		}
		got := imports["src/sample.pas"]
		if len(got) != len(want) {
			t.Fatalf("%s: imports = %#v, want %#v", step, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: imports = %#v, want %#v", step, got, want)
			}
		}
		r.assertFreshParity(t, step)
	}

	assertImports("fresh", []string{"SysUtils", "Classes"})

	if err := r.store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(r.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	r.store = reopened
	r.idx = New(reopened, lifecycleRegistry(), nil)
	t.Cleanup(func() { _ = reopened.Close() })
	assertImports("reopen", []string{"SysUtils", "Classes"})

	r.write(t, "src/sample.pas", "unit Sample; interface uses SysUtils; implementation end.")
	r.update(t, "src/sample.pas")
	assertImports("removed import", []string{"SysUtils"})

	r.remove(t, "src/sample.pas")
	r.update(t, "src/sample.pas")
	imports, err := r.store.AllImports(r.ctx, r.repoID)
	if err != nil {
		t.Fatal(err)
	}
	if len(imports) != 0 {
		t.Fatalf("removed file imports = %#v, want none", imports)
	}
	r.assertFreshParity(t, "removed file")
}
