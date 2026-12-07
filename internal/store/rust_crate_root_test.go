package store

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"testing"
)

// rustCrateRootFixture builds a Rust repository whose crate_root column starts
// empty everywhere, so the resolver's own persistence is the only thing that
// can fill it in. root is a conventional crate root; each module gets a
// `mod <name>;` declaration in that root, which is the primary membership
// evidence.
type rustCrateRootFixture struct {
	store   *Store
	repoID  int64
	rootID  int64
	modules map[string]int64
}

func newRustCrateRootFixture(t *testing.T, ctx context.Context, root string, modules ...string) *rustCrateRootFixture {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "graph.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	repo, err := s.UpsertRepo(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &rustCrateRootFixture{store: s, repoID: repo.ID, modules: map[string]int64{}}
	f.rootID = f.addFile(t, ctx, root, "crate")
	dir := root[:len(root)-len(filepath.Base(root))]
	for _, name := range modules {
		f.modules[name] = f.addFile(t, ctx, dir+name+".rs", "crate::"+name)
		f.declare(t, ctx, f.rootID, "crate", name, name)
	}
	return f
}

// addFile inserts a Rust file with empty crate_root: unproven membership.
func (f *rustCrateRootFixture) addFile(t *testing.T, ctx context.Context, path, module string) int64 {
	t.Helper()
	id, err := insertTestFileLang(ctx, f.store, f.repoID, path, "rust")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.db.ExecContext(ctx, `INSERT INTO file_scope_evidence(repo_id,file_id,language,module_path,crate_root) VALUES(?,?,?,?,'')`, f.repoID, id, "rust", module); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *rustCrateRootFixture) declare(t *testing.T, ctx context.Context, owner int64, ownerModule, name, external string) {
	t.Helper()
	if _, err := f.store.db.ExecContext(ctx, `INSERT INTO rust_module_evidence(repo_id,file_id,owner_module,module_name,external_path,visibility) VALUES(?,?,?,?,?,?)`, f.repoID, owner, ownerModule, name, external, "private"); err != nil {
		t.Fatal(err)
	}
}

func (f *rustCrateRootFixture) setCrateRoot(t *testing.T, ctx context.Context, fileID int64, root string) {
	t.Helper()
	if _, err := f.store.db.ExecContext(ctx, `UPDATE file_scope_evidence SET crate_root=? WHERE repo_id=? AND file_id=?`, root, f.repoID, fileID); err != nil {
		t.Fatal(err)
	}
}

// crateRoots reads back the persisted membership keyed by file path.
func (f *rustCrateRootFixture) crateRoots(t *testing.T, ctx context.Context) map[string]string {
	t.Helper()
	rows, err := f.store.db.QueryContext(ctx, `SELECT fl.path,e.crate_root FROM file_scope_evidence e JOIN files fl ON fl.id=e.file_id WHERE e.repo_id=? AND e.language='rust'`, f.repoID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var path, root string
		if err := rows.Scan(&path, &root); err != nil {
			t.Fatal(err)
		}
		out[path] = root
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *rustCrateRootFixture) resolveAll(t *testing.T, ctx context.Context) {
	t.Helper()
	tx, err := f.store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolveRustModuleScope(ctx, tx, f.repoID, nil); err != nil {
		_ = tx.Rollback()
		t.Fatalf("resolve: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestRustRootsForPathsUsesCanonicalChangedPath(t *testing.T) {
	ctx := context.Background()
	f := newRustCrateRootFixture(t, ctx, "crate_a/src/lib.rs", "foo")
	f.setCrateRoot(t, ctx, f.modules["foo"], "crate_a/src/lib.rs")

	got, err := f.store.rustRootsForPaths(ctx, f.repoID, []string{"crate_a/src/foo.rs", "crate_a/src/foo.rs"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("rustRootsForPaths() = %v, want one crate root", got)
	}
	if _, ok := got["crate_a/src/lib.rs"]; !ok {
		t.Fatalf("rustRootsForPaths() = %v, want crate_a/src/lib.rs", got)
	}
}

// TestRustCrateRootPersistenceWritesEveryBatch is the contract test for the
// crate-root CASE update: every proven membership must land, at one row, at
// several rows, and across more rows than one statement's parameter budget
// allows.
func TestRustCrateRootPersistenceWritesEveryBatch(t *testing.T) {
	ctx := context.Background()
	// One module past the CASE writer's batch boundary is what proves batching;
	// the root file makes it batch+1 rows in total. Larger fixtures prove the
	// same thing and only cost runtime.
	for _, moduleCount := range []int{0, 1, 2, sqliteBatchSize(1, 3)} {
		t.Run(fmt.Sprintf("modules=%d", moduleCount), func(t *testing.T) {
			modules := make([]string, 0, moduleCount)
			for i := 0; i < moduleCount; i++ {
				modules = append(modules, fmt.Sprintf("m%04d", i))
			}
			f := newRustCrateRootFixture(t, ctx, "src/lib.rs", modules...)
			f.resolveAll(t, ctx)
			got := f.crateRoots(t, ctx)
			if got["src/lib.rs"] != "src/lib.rs" {
				t.Fatalf("crate root file: crate_root=%q, want %q", got["src/lib.rs"], "src/lib.rs")
			}
			for _, name := range modules {
				path := "src/" + name + ".rs"
				if got[path] != "src/lib.rs" {
					t.Fatalf("%s: crate_root=%q, want %q", path, got[path], "src/lib.rs")
				}
			}
			if len(got) != moduleCount+1 {
				t.Fatalf("evidence rows = %d, want %d", len(got), moduleCount+1)
			}
		})
	}
}

// TestRustCrateRootClearsLostMembership pins the lifecycle contract: crate_root
// is derived evidence of *current* proven membership, so a file that loses its
// `mod` declaration loses its persisted root too.
func TestRustCrateRootClearsLostMembership(t *testing.T) {
	ctx := context.Background()
	f := newRustCrateRootFixture(t, ctx, "src/lib.rs", "helper")
	f.resolveAll(t, ctx)
	if got := f.crateRoots(t, ctx)["src/helper.rs"]; got != "src/lib.rs" {
		t.Fatalf("crate_root=%q before removal, want %q", got, "src/lib.rs")
	}
	if _, err := f.store.db.ExecContext(ctx, `DELETE FROM rust_module_evidence WHERE repo_id=?`, f.repoID); err != nil {
		t.Fatal(err)
	}
	f.resolveAll(t, ctx)
	if got := f.crateRoots(t, ctx)["src/helper.rs"]; got != "" {
		t.Fatalf("crate_root=%q after the declaration was removed, want it cleared", got)
	}
}

// TestRustCrateRootDoesNotProveItself is the semantic half: a persisted
// crate_root with no surviving declaration must not bootstrap itself into
// continued membership, or an incremental run resolves edges a fresh index
// leaves unresolved.
func TestRustCrateRootDoesNotProveItself(t *testing.T) {
	ctx := context.Background()
	f := newRustCrateRootFixture(t, ctx, "src/lib.rs")
	helper := f.addFile(t, ctx, "src/helper.rs", "crate::helper")
	f.setCrateRoot(t, ctx, helper, "src/lib.rs")
	target, err := insertTestSymbolLang(ctx, f.store, f.repoID, helper, "helper", "crate::helper::helper", "rust")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.db.ExecContext(ctx, `UPDATE symbols SET visibility='public' WHERE id=?`, target); err != nil {
		t.Fatal(err)
	}
	src, err := insertTestSymbolLang(ctx, f.store, f.repoID, f.rootID, "run", "crate::run", "rust")
	if err != nil {
		t.Fatal(err)
	}
	edge, err := insertTestEdge(ctx, f.store, f.repoID, f.rootID, src, "crate::helper::helper")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.resolveRustModuleScopeStandalone(ctx, f.repoID, map[int64]struct{}{edge: {}}); err != nil {
		t.Fatal(err)
	}
	var dst any
	var strategy string
	if err := f.store.db.QueryRowContext(ctx, `SELECT dst_symbol_id,resolution_strategy FROM edges WHERE id=?`, edge).Scan(&dst, &strategy); err != nil {
		t.Fatal(err)
	}
	if dst != nil {
		t.Fatalf("edge bound to %v via %q on a stale crate_root alone, want unresolved", dst, strategy)
	}
	if got := f.crateRoots(t, ctx)["src/helper.rs"]; got != "" {
		t.Fatalf("stale crate_root=%q survived recomputation, want it cleared", got)
	}
}

// TestRustCrateRootKeepsCratesIsolated proves the write does not leak
// membership across independent crate roots when both spell the same module
// names.
func TestRustCrateRootKeepsCratesIsolated(t *testing.T) {
	ctx := context.Background()
	f := newRustCrateRootFixture(t, ctx, "src/lib.rs")
	alt := f.addFile(t, ctx, "alt/main.rs", "crate")
	// This test's contract is cross-crate isolation of identical module names,
	// not batching -- the CASE writer's batch behaviour is proven by
	// TestRustCrateRootPersistenceWritesEveryBatch and
	// TestUpdateRustCrateRootsBindsCorrectGroups, and isolation at batch scale
	// by TestRustScopeResolvesEveryCrateAcrossRootBatches.
	const perCrate = 3
	want := map[string]string{"src/lib.rs": "src/lib.rs", "alt/main.rs": "alt/main.rs"}
	for i := 0; i < perCrate; i++ {
		name := fmt.Sprintf("m%04d", i)
		f.addFile(t, ctx, "src/"+name+".rs", "crate::"+name)
		f.declare(t, ctx, f.rootID, "crate", name, name)
		want["src/"+name+".rs"] = "src/lib.rs"
		f.addFile(t, ctx, "alt/"+name+".rs", "crate::"+name)
		f.declare(t, ctx, alt, "crate", name, name)
		want["alt/"+name+".rs"] = "alt/main.rs"
	}
	f.resolveAll(t, ctx)
	got := f.crateRoots(t, ctx)
	if len(got) != len(want) {
		t.Fatalf("evidence rows = %d, want %d", len(got), len(want))
	}
	paths := make([]string, 0, len(want))
	for path := range want {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if got[path] != want[path] {
			t.Fatalf("%s: crate_root=%q, want %q", path, got[path], want[path])
		}
	}
}

// TestRustCrateRootConvergesWithFullRecompute is the fresh/incremental contract
// on the persisted column itself: whatever a scoped pass leaves behind, a full
// recompute over the same evidence must agree with it exactly.
func TestRustCrateRootConvergesWithFullRecompute(t *testing.T) {
	ctx := context.Background()
	f := newRustCrateRootFixture(t, ctx, "src/lib.rs", "a", "b", "c")
	f.resolveAll(t, ctx)
	afterFull := f.crateRoots(t, ctx)

	// Drop one declaration and rerun the scoped pass the way an update would.
	if _, err := f.store.db.ExecContext(ctx, `DELETE FROM rust_module_evidence WHERE repo_id=? AND module_name='b'`, f.repoID); err != nil {
		t.Fatal(err)
	}
	src, err := insertTestSymbolLang(ctx, f.store, f.repoID, f.rootID, "run", "crate::run", "rust")
	if err != nil {
		t.Fatal(err)
	}
	edge, err := insertTestEdge(ctx, f.store, f.repoID, f.rootID, src, "crate::b::helper")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.resolveRustModuleScopeStandalone(ctx, f.repoID, map[int64]struct{}{edge: {}}); err != nil {
		t.Fatal(err)
	}
	afterIncremental := f.crateRoots(t, ctx)
	if afterIncremental["src/b.rs"] != "" {
		t.Fatalf("src/b.rs kept crate_root %q after its declaration went away", afterIncremental["src/b.rs"])
	}
	if afterIncremental["src/a.rs"] != "src/lib.rs" || afterIncremental["src/c.rs"] != "src/lib.rs" {
		t.Fatalf("untouched modules lost membership: %v", afterIncremental)
	}

	f.resolveAll(t, ctx)
	afterRecompute := f.crateRoots(t, ctx)
	if len(afterRecompute) != len(afterIncremental) {
		t.Fatalf("recompute has %d rows, incremental had %d", len(afterRecompute), len(afterIncremental))
	}
	for path, root := range afterIncremental {
		if afterRecompute[path] != root {
			t.Fatalf("%s: incremental %q, full recompute %q", path, root, afterRecompute[path])
		}
	}
	if afterFull["src/b.rs"] != "src/lib.rs" {
		t.Fatalf("fixture never proved src/b.rs in the first place: %v", afterFull)
	}
}

// TestRustCrateRootDiscoveryUsesLogicalSlashOnly pins the path half of the
// discovery predicate to logical identity. Under a root's directory means a
// '/'-terminated prefix of the stored bytes; a row whose only claim to the
// crate is a backslash spelling of that directory is a differently named file
// at the repository root and must not be discovered. The all-backslash rows
// are exactly what the retired dual-spelling predicate used to match.
func TestRustCrateRootDiscoveryUsesLogicalSlashOnly(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "graph.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	repo, err := s.UpsertRepo(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, spec := range []struct{ path, module string }{
		{"crate_a/x/src/lib.rs", "crate"},
		{"crate_a/x/src/util.rs", "crate::util"},
		{`crate_a\x\src\lib.rs`, "crate"},
		{`crate_a\x\src\util.rs`, "crate::util"},
		{`crate_a/x\src/lib.rs`, "crate"},
		{`crate_a/x\src/util.rs`, "crate::util"},
		{"other/lib.rs", "crate"},
	} {
		id, err := insertTestFileLang(ctx, s, repo.ID, spec.path, "rust")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO file_scope_evidence(repo_id,file_id,language,module_path,crate_root) VALUES(?,?,?,?,'')`, repo.ID, id, "rust", spec.module); err != nil {
			t.Fatal(err)
		}
		ids[spec.path] = id
	}
	scoped, err := s.rustScopedFileIDs(ctx, repo.ID, map[string]struct{}{"crate_a/x/src/lib.rs": {}})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"crate_a/x/src/lib.rs", "crate_a/x/src/util.rs"} {
		if _, ok := scoped[ids[path]]; !ok {
			t.Fatalf("%s was not discovered: %v", path, scoped)
		}
	}
	if len(scoped) != 2 {
		t.Fatalf("scoped %d files, want only the two slash-form crate members: %v", len(scoped), scoped)
	}
	// The stored bytes stay distinct rows; nothing folded them together.
	var distinct int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT path) FROM files WHERE repo_id=?`, repo.ID).Scan(&distinct); err != nil {
		t.Fatal(err)
	}
	if distinct != len(ids) {
		t.Fatalf("stored %d distinct paths, want %d", distinct, len(ids))
	}
}

// TestRustCrateRootRestoresMembershipOnBlankRoot walks the full membership
// lifecycle: proven, lost when the `mod` declaration goes away, and regained
// when it comes back. Step three depends on the blank-root discovery branch of
// the predicate, because by then the file's cached crate_root is empty and only
// its stored path can bring it back into scope.
func TestRustCrateRootRestoresMembershipOnBlankRoot(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "graph.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	repo, err := s.UpsertRepo(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	addFile := func(path, module string) int64 {
		id, err := insertTestFileLang(ctx, s, repo.ID, path, "rust")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO file_scope_evidence(repo_id,file_id,language,module_path,crate_root) VALUES(?,?,?,?,'')`, repo.ID, id, "rust", module); err != nil {
			t.Fatal(err)
		}
		return id
	}
	declare := func(owner int64) {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO rust_module_evidence(repo_id,file_id,owner_module,module_name,external_path,visibility) VALUES(?,?,?,?,?,?)`, repo.ID, owner, "crate", "util", "util", "private"); err != nil {
			t.Fatal(err)
		}
	}
	crateRoot := func(fileID int64) string {
		var root string
		if err := s.db.QueryRowContext(ctx, `SELECT crate_root FROM file_scope_evidence WHERE repo_id=? AND file_id=?`, repo.ID, fileID).Scan(&root); err != nil {
			t.Fatal(err)
		}
		return root
	}

	lib := addFile("src/lib.rs", "crate")
	util := addFile("src/util.rs", "crate::util")
	declare(lib)
	target, err := insertTestSymbolLang(ctx, s, repo.ID, util, "helper", "crate::util::helper", "rust")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE symbols SET visibility='public' WHERE id=?`, target); err != nil {
		t.Fatal(err)
	}
	src, err := insertTestSymbolLang(ctx, s, repo.ID, lib, "run", "crate::run", "rust")
	if err != nil {
		t.Fatal(err)
	}
	edge, err := insertTestEdge(ctx, s, repo.ID, lib, src, "crate::util::helper")
	if err != nil {
		t.Fatal(err)
	}
	scoped := func() {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, `UPDATE edges SET `+resolverClearResolutionSQL+` WHERE id=?`, edge); err != nil {
			t.Fatal(err)
		}
		if _, err := s.resolveRustModuleScopeStandalone(ctx, repo.ID, map[int64]struct{}{edge: {}}); err != nil {
			t.Fatal(err)
		}
	}
	bound := func() int64 {
		var got int64
		if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(dst_symbol_id,0) FROM edges WHERE id=?`, edge).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	scoped()
	if crateRoot(util) != "src/lib.rs" || bound() != target {
		t.Fatalf("declared: crate_root=%q bound=%d, want %q and %d", crateRoot(util), bound(), "src/lib.rs", target)
	}

	if _, err := s.db.ExecContext(ctx, `DELETE FROM rust_module_evidence WHERE repo_id=?`, repo.ID); err != nil {
		t.Fatal(err)
	}
	scoped()
	if crateRoot(util) != "" || bound() != 0 {
		t.Fatalf("removed: crate_root=%q bound=%d, want cleared and unresolved", crateRoot(util), bound())
	}

	declare(lib)
	scoped()
	if crateRoot(util) != "src/lib.rs" || bound() != target {
		t.Fatalf("restored: crate_root=%q bound=%d, want %q and %d", crateRoot(util), bound(), "src/lib.rs", target)
	}
}

// TestConventionalRustRootUsesLogicalSlashOnly pins the root test to the file
// name after the last '/'. A backslash is filename data, so `x\lib.rs` is not
// a lib.rs and the returned root is always the stored bytes themselves.
func TestConventionalRustRootUsesLogicalSlashOnly(t *testing.T) {
	for _, tc := range []struct{ path, want string }{
		{"crate_a/src/lib.rs", "crate_a/src/lib.rs"},
		{"crate_a/src/main.rs", "crate_a/src/main.rs"},
		{"lib.rs", "lib.rs"},
		{"crate_a/src/x.rs", ""},
		{"crate_a/x/src/lib.rs", "crate_a/x/src/lib.rs"},
		{`crate_a/x\src/lib.rs`, `crate_a/x\src/lib.rs`},
		{`crate_a/src/x\lib.rs`, ""},
		{`crate\x\lib.rs`, ""},
		{`crate_a\src\main.rs`, ""},
	} {
		if got := conventionalRustRoot(tc.path); got != tc.want {
			t.Errorf("conventionalRustRoot(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

// TestRustRootsForPathsBackslashIsNotASeparator pins the changed-path root
// seed to logical identity. `crate_a/src/x\lib.rs` is a file named `x\lib.rs`
// in crate_a/src; folding its backslash used to seed the nested crate root
// `crate_a/src/x/lib.rs`, a different stored file. It must instead recover
// the enclosing crate_a/src/lib.rs, while the slash sibling keeps its own root
// and both rows keep their exact bytes.
func TestRustRootsForPathsBackslashIsNotASeparator(t *testing.T) {
	ctx := context.Background()
	f := newRustCrateRootFixture(t, ctx, "crate_a/src/lib.rs", "foo")
	f.setCrateRoot(t, ctx, f.rootID, "crate_a/src/lib.rs")
	f.setCrateRoot(t, ctx, f.modules["foo"], "crate_a/src/lib.rs")
	nested := f.addFile(t, ctx, "crate_a/src/x/lib.rs", "crate")
	f.setCrateRoot(t, ctx, nested, "crate_a/src/x/lib.rs")
	f.addFile(t, ctx, `crate_a/src/x\lib.rs`, "crate::x")

	got, err := f.store.rustRootsForPaths(ctx, f.repoID, []string{`crate_a/src/x\lib.rs`})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("rustRootsForPaths(crate_a/src/x\\lib.rs) = %v, want exactly one root", got)
	}
	if _, ok := got["crate_a/src/lib.rs"]; !ok {
		t.Fatalf("rustRootsForPaths(crate_a/src/x\\lib.rs) = %v, want the enclosing crate_a/src/lib.rs", got)
	}
	roots := f.crateRoots(t, ctx)
	// The recovered root is a discovery seed, not membership: no `mod`
	// declaration reaches the backslash file, so it persists no crate.
	if roots[`crate_a/src/x\lib.rs`] != "" {
		t.Fatalf("backslash file persisted crate_root %q, want empty (undeclared)", roots[`crate_a/src/x\lib.rs`])
	}
	if roots["crate_a/src/x/lib.rs"] != "crate_a/src/x/lib.rs" {
		t.Fatalf("nested crate root persisted %q, want itself", roots["crate_a/src/x/lib.rs"])
	}
	for _, path := range []string{"crate_a/src/x/lib.rs", `crate_a/src/x\lib.rs`} {
		if _, ok := roots[path]; !ok {
			t.Fatalf("stored path %q missing from read-back %v", path, roots)
		}
	}

	sibling, err := f.store.rustRootsForPaths(ctx, f.repoID, []string{"crate_a/src/x/lib.rs"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sibling) != 1 {
		t.Fatalf("rustRootsForPaths(crate_a/src/x/lib.rs) = %v, want exactly one root", sibling)
	}
	if _, ok := sibling["crate_a/src/x/lib.rs"]; !ok {
		t.Fatalf("rustRootsForPaths(crate_a/src/x/lib.rs) = %v, want itself", sibling)
	}
}

// TestRustConventionalRootDiscoveryIgnoresBackslashLibRs pins the last-resort
// root discovery, which runs when nothing has a persisted crate_root yet. Only
// a file whose name after the last '/' is lib.rs or main.rs is a conventional
// root: `crate_b\src\lib.rs` is a repository-root file, not a nested lib.rs,
// so a changed `crate_b\src\foo.rs` recovers no root, while the slash-form
// crate discovers normally.
func TestRustConventionalRootDiscoveryIgnoresBackslashLibRs(t *testing.T) {
	ctx := context.Background()
	f := newRustCrateRootFixture(t, ctx, "crate_a/src/lib.rs", "foo")
	f.addFile(t, ctx, `crate_b\src\lib.rs`, "crate")
	f.addFile(t, ctx, `crate_b\src\foo.rs`, "crate::foo")
	f.addFile(t, ctx, `crate_a/src/x\lib.rs`, "crate::x")

	got, err := f.store.rustRootsForPaths(ctx, f.repoID, []string{"crate_a/src/foo.rs"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("rustRootsForPaths(crate_a/src/foo.rs) = %v, want exactly one root", got)
	}
	if _, ok := got["crate_a/src/lib.rs"]; !ok {
		t.Fatalf("rustRootsForPaths(crate_a/src/foo.rs) = %v, want crate_a/src/lib.rs", got)
	}
	// The write-back only fires for the one recovered root, so undo it to keep
	// the next lookups on the discovery branch.
	f.setCrateRoot(t, ctx, f.modules["foo"], "")

	none, err := f.store.rustRootsForPaths(ctx, f.repoID, []string{`crate_b\src\foo.rs`})
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("rustRootsForPaths(crate_b\\src\\foo.rs) = %v, want no root: crate_b\\src\\lib.rs is not a lib.rs", none)
	}

	// `crate_a/src/x\lib.rs` is not a root itself; it lives in crate_a/src
	// and is neither ambiguous with nor aliased to a nested crate_a/src/x/lib.rs.
	enclosing, err := f.store.rustRootsForPaths(ctx, f.repoID, []string{`crate_a/src/x\lib.rs`})
	if err != nil {
		t.Fatal(err)
	}
	if len(enclosing) != 1 {
		t.Fatalf("rustRootsForPaths(crate_a/src/x\\lib.rs) = %v, want exactly one root", enclosing)
	}
	if _, ok := enclosing["crate_a/src/lib.rs"]; !ok {
		t.Fatalf("rustRootsForPaths(crate_a/src/x\\lib.rs) = %v, want crate_a/src/lib.rs", enclosing)
	}
}

// TestRustModuleResolutionIgnoresBackslashFileAlias pins the module-to-file
// match in the resolver to stored bytes. `mod x;` in crate_a/src/lib.rs names
// crate_a/src/x.rs; a repository-root file literally named `crate_a/src\x.rs`
// used to fold to the same spelling and turn the declaration ambiguous.
func TestRustModuleResolutionIgnoresBackslashFileAlias(t *testing.T) {
	ctx := context.Background()
	f := newRustCrateRootFixture(t, ctx, "crate_a/src/lib.rs", "x")
	alias := f.addFile(t, ctx, `crate_a/src\x.rs`, "crate::x")
	target, err := insertTestSymbolLang(ctx, f.store, f.repoID, f.modules["x"], "helper", "crate::x::helper", "rust")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.db.ExecContext(ctx, `UPDATE symbols SET visibility='public' WHERE id=?`, target); err != nil {
		t.Fatal(err)
	}
	decoy, err := insertTestSymbolLang(ctx, f.store, f.repoID, alias, "helper", "crate::x::helper", "rust")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.db.ExecContext(ctx, `UPDATE symbols SET visibility='public' WHERE id=?`, decoy); err != nil {
		t.Fatal(err)
	}
	src, err := insertTestSymbolLang(ctx, f.store, f.repoID, f.rootID, "run", "crate::run", "rust")
	if err != nil {
		t.Fatal(err)
	}
	edge, err := insertTestEdge(ctx, f.store, f.repoID, f.rootID, src, "crate::x::helper")
	if err != nil {
		t.Fatal(err)
	}
	f.resolveAll(t, ctx)
	var got int64
	if err := f.store.db.QueryRowContext(ctx, `SELECT COALESCE(dst_symbol_id,0) FROM edges WHERE id=?`, edge).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != target {
		t.Fatalf("crate::x::helper bound to %d, want %d (crate_a/src/x.rs); the backslash-named file is not mod x", got, target)
	}
	roots := f.crateRoots(t, ctx)
	if roots["crate_a/src/x.rs"] != "crate_a/src/lib.rs" {
		t.Fatalf("crate_a/src/x.rs crate_root=%q, want crate_a/src/lib.rs", roots["crate_a/src/x.rs"])
	}
	if roots[`crate_a/src\x.rs`] != "" {
		t.Fatalf("crate_a/src\\x.rs crate_root=%q, want unproven", roots[`crate_a/src\x.rs`])
	}
}

// TestRustRootsForPathsKeepsDistinctLogicalIdentities pins the changed-path
// lookup to raw `files.path` bytes. `crate_a/src/x\y.rs` is one stored file
// whose proven membership is crate_b; the former CanonicalRelPath call rewrote
// it to `crate_a/src/x/y.rs` on Windows, matched the slash sibling's row, and
// returned that sibling's crate_a instead. On POSIX the old code also passes; a
// Windows host is where it reverse-fails.
func TestRustRootsForPathsKeepsDistinctLogicalIdentities(t *testing.T) {
	ctx := context.Background()
	f := newRustCrateRootFixture(t, ctx, "crate_a/src/lib.rs", "foo")
	f.setCrateRoot(t, ctx, f.rootID, "crate_a/src/lib.rs")
	f.setCrateRoot(t, ctx, f.modules["foo"], "crate_a/src/lib.rs")
	rootB := f.addFile(t, ctx, "crate_b/src/lib.rs", "crate")
	f.setCrateRoot(t, ctx, rootB, "crate_b/src/lib.rs")
	slash := f.addFile(t, ctx, "crate_a/src/x/y.rs", "crate::x::y")
	f.setCrateRoot(t, ctx, slash, "crate_a/src/lib.rs")
	backslash := f.addFile(t, ctx, `crate_a/src/x\y.rs`, "crate::y")
	f.setCrateRoot(t, ctx, backslash, "crate_b/src/lib.rs")

	for _, tc := range []struct {
		path string
		want string
	}{
		{`crate_a/src/x\y.rs`, "crate_b/src/lib.rs"},
		{"crate_a/src/x/y.rs", "crate_a/src/lib.rs"},
	} {
		got, err := f.store.rustRootsForPaths(ctx, f.repoID, []string{tc.path})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("rustRootsForPaths(%q) = %v, want exactly one root", tc.path, got)
		}
		if _, ok := got[tc.want]; !ok {
			t.Fatalf("rustRootsForPaths(%q) = %v, want %s", tc.path, got, tc.want)
		}
	}
}

// rustPublicFn inserts a public Rust function symbol in file.
func (f *rustCrateRootFixture) rustPublicFn(t *testing.T, ctx context.Context, file int64, name, qualified string) int64 {
	t.Helper()
	id, err := insertTestSymbolLang(ctx, f.store, f.repoID, file, name, qualified, "rust")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.db.ExecContext(ctx, `UPDATE symbols SET visibility='public' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	return id
}

// rustEdgeFromRoot adds `fn run` to the crate root and an edge from it to target.
func (f *rustCrateRootFixture) rustEdgeFromRoot(t *testing.T, ctx context.Context, target string) int64 {
	t.Helper()
	src, err := insertTestSymbolLang(ctx, f.store, f.repoID, f.rootID, "run", "crate::run", "rust")
	if err != nil {
		t.Fatal(err)
	}
	edge, err := insertTestEdge(ctx, f.store, f.repoID, f.rootID, src, target)
	if err != nil {
		t.Fatal(err)
	}
	return edge
}

func (f *rustCrateRootFixture) boundTarget(t *testing.T, ctx context.Context, edge int64) int64 {
	t.Helper()
	var got int64
	if err := f.store.db.QueryRowContext(ctx, `SELECT COALESCE(dst_symbol_id,0) FROM edges WHERE id=?`, edge).Scan(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

// TestRustModuleResolutionNestedModRs walks the mod.rs layout with
// declaring-file-relative evidence: `mod foo;` in lib.rs is the stem `foo`,
// which the store joins to crate_a/src/foo/mod.rs; `mod bar;` inside that
// mod.rs is the sibling stem `bar`, joined to crate_a/src/foo/bar.rs. The
// decoy other/foo/mod.rs shares the `/foo/mod.rs` suffix and must not count.
func TestRustModuleResolutionNestedModRs(t *testing.T) {
	ctx := context.Background()
	f := newRustCrateRootFixture(t, ctx, "crate_a/src/lib.rs")
	f.addFile(t, ctx, "other/foo/mod.rs", "crate::foo")
	modRS := f.addFile(t, ctx, "crate_a/src/foo/mod.rs", "crate::foo")
	f.declare(t, ctx, f.rootID, "crate", "foo", "foo")
	bar := f.addFile(t, ctx, "crate_a/src/foo/bar.rs", "crate::foo::bar")
	f.declare(t, ctx, modRS, "crate::foo", "bar", "bar")
	target := f.rustPublicFn(t, ctx, bar, "helper", "crate::foo::bar::helper")
	edge := f.rustEdgeFromRoot(t, ctx, "crate::foo::bar::helper")
	f.resolveAll(t, ctx)
	if got := f.boundTarget(t, ctx, edge); got != target {
		t.Fatalf("crate::foo::bar::helper bound to %d, want %d", got, target)
	}
	roots := f.crateRoots(t, ctx)
	for _, p := range []string{"crate_a/src/foo/mod.rs", "crate_a/src/foo/bar.rs"} {
		if roots[p] != "crate_a/src/lib.rs" {
			t.Fatalf("%s crate_root=%q, want crate_a/src/lib.rs", p, roots[p])
		}
	}
	if roots["other/foo/mod.rs"] != "" {
		t.Fatalf("other/foo/mod.rs crate_root=%q, want unproven", roots["other/foo/mod.rs"])
	}
}

// TestRustModuleResolutionIsRootedAtDeclaringFile is the negative control for
// suffix matching. `mod foo;` in crate_a/src/lib.rs names exactly
// crate_a/src/foo.rs; vendor/src/foo.rs ends in the same `/foo.rs` and must be
// neither chosen nor allowed to make the declaration ambiguous.
func TestRustModuleResolutionIsRootedAtDeclaringFile(t *testing.T) {
	ctx := context.Background()
	f := newRustCrateRootFixture(t, ctx, "crate_a/src/lib.rs", "foo")
	decoy := f.addFile(t, ctx, "vendor/src/foo.rs", "crate::foo")
	target := f.rustPublicFn(t, ctx, f.modules["foo"], "helper", "crate::foo::helper")
	f.rustPublicFn(t, ctx, decoy, "helper", "crate::foo::helper")
	edge := f.rustEdgeFromRoot(t, ctx, "crate::foo::helper")
	f.resolveAll(t, ctx)
	if got := f.boundTarget(t, ctx, edge); got != target {
		t.Fatalf("crate::foo::helper bound to %d, want %d (crate_a/src/foo.rs); vendor/src/foo.rs only shares a suffix", got, target)
	}
	roots := f.crateRoots(t, ctx)
	if roots["crate_a/src/foo.rs"] != "crate_a/src/lib.rs" {
		t.Fatalf("crate_a/src/foo.rs crate_root=%q, want crate_a/src/lib.rs", roots["crate_a/src/foo.rs"])
	}
	if roots["vendor/src/foo.rs"] != "" {
		t.Fatalf("vendor/src/foo.rs crate_root=%q, want unproven", roots["vendor/src/foo.rs"])
	}
}

// TestRustModuleResolutionKeepsBackslashDeclaringFileAsData joins evidence to
// stored bytes only. The declaring file crate_a/src/x\y.rs is one logical file
// whose stem is `x\y`; its `mod foo;` names crate_a/src/x\y/foo.rs, not the
// slash-spelled crate_a/src/x/y/foo.rs that separator folding would produce.
func TestRustModuleResolutionKeepsBackslashDeclaringFileAsData(t *testing.T) {
	ctx := context.Background()
	f := newRustCrateRootFixture(t, ctx, "crate_a/src/lib.rs", `x\y`)
	real := f.addFile(t, ctx, `crate_a/src/x\y/foo.rs`, `crate::x\y::foo`)
	f.declare(t, ctx, f.modules[`x\y`], `crate::x\y`, "foo", `x\y/foo`)
	slash := f.addFile(t, ctx, "crate_a/src/x/y/foo.rs", "crate::x::y::foo")
	target := f.rustPublicFn(t, ctx, real, "helper", `crate::x\y::foo::helper`)
	f.rustPublicFn(t, ctx, slash, "helper", `crate::x\y::foo::helper`)
	edge := f.rustEdgeFromRoot(t, ctx, `crate::x\y::foo::helper`)
	f.resolveAll(t, ctx)
	if got := f.boundTarget(t, ctx, edge); got != target {
		t.Fatalf("bound to %d, want %d (crate_a/src/x\\y/foo.rs); the slash sibling is a different file", got, target)
	}
	roots := f.crateRoots(t, ctx)
	if roots[`crate_a/src/x\y/foo.rs`] != "crate_a/src/lib.rs" {
		t.Fatalf("crate_a/src/x\\y/foo.rs crate_root=%q, want crate_a/src/lib.rs", roots[`crate_a/src/x\y/foo.rs`])
	}
	if roots["crate_a/src/x/y/foo.rs"] != "" {
		t.Fatalf("crate_a/src/x/y/foo.rs crate_root=%q, want unproven", roots["crate_a/src/x/y/foo.rs"])
	}
}

func TestBuildRustModuleGraph(t *testing.T) {
	files := map[int64]rustScopeFile{
		1: {id: 1, path: "src/lib.rs", module: "crate"},
		2: {id: 2, path: "src/child.rs", module: "crate::child"},
	}
	graph := buildRustModuleGraph(files, []rustScopeModule{{file: 1, owner: "crate", name: "child", external: "child"}}, conventionalRustRoot)
	if got := graph.rootOfFile[2]; got != "src/lib.rs" {
		t.Fatalf("child root = %q, want %q", got, "src/lib.rs")
	}
	if got := graph.moduleFiles["src/lib.rs\x00crate::child"]; len(got) != 1 || got[0] != 2 {
		t.Fatalf("child module members = %v, want [2]", got)
	}
}
