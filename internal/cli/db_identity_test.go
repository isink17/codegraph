package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/isink17/codegraph/internal/config"
	"github.com/isink17/codegraph/internal/store"
)

func TestV2RepoPathIgnoresLegacyDatabase(t *testing.T) {
	repoRoot := t.TempDir()
	legacy := filepath.Join(repoRoot, config.RepoArtifactsDir, "codegraph.sqlite")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}
	canonical, err := store.CanonicalRepoPath(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	path, err := dbPathForRepo(config.Config{DBDir: config.RepoDBDir}, repoRoot, canonical)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(canonical, config.RepoArtifactsDir, store.RepoDatabaseFileName)
	if path != want {
		t.Fatalf("v2 path = %q, want %q", path, want)
	}
	if _, err := openIndexedRepoReadOnly(context.Background(), config.Config{DBDir: config.RepoDBDir}, repoRoot); err == nil {
		t.Fatal("legacy database treated as indexed v2 database")
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("legacy database removed: %v", err)
	}
}

func TestV2CustomDatabasePathIsVersioned(t *testing.T) {
	repoRoot := t.TempDir()
	canonical, err := store.CanonicalRepoPath(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := repoDBPathsForRepo(config.Config{DBDir: filepath.Join(t.TempDir(), "db")}, repoRoot, canonical)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || filepath.Base(paths[0]) == "codegraph.sqlite" || filepath.Ext(paths[0]) != ".sqlite" {
		t.Fatalf("custom v2 path = %#v", paths)
	}
}

func TestV2RemovalLeavesLegacyArtifacts(t *testing.T) {
	repoRoot := t.TempDir()
	legacy := filepath.Join(repoRoot, config.RepoArtifactsDir, "codegraph.sqlite")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{legacy, legacy + "-wal", legacy + "-shm", legacy + "-journal"} {
		if err := os.WriteFile(path, []byte(path), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	canonical, err := store.CanonicalRepoPath(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := removeRepoDBFiles(config.Config{DBDir: config.RepoDBDir}, repoRoot, canonical); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{legacy, legacy + "-wal", legacy + "-shm", legacy + "-journal"} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("legacy artifact removed: %s: %v", path, err)
		}
	}
}
func TestV2CustomDatabasePathUsesSameIdentityForCaseAlias(t *testing.T) {
	parent := t.TempDir()
	repoRoot := filepath.Join(parent, "casealias")
	if err := os.Mkdir(repoRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(parent, "CASEALIAS")
	if alias == repoRoot {
		t.Fatal("case alias must use a distinct spelling")
	}
	if _, err := os.Stat(alias); err != nil {
		t.Skipf("filesystem is case-sensitive or alias unavailable: %v", err)
	}
	originalInfo, err := os.Stat(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	aliasInfo, err := os.Stat(alias)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(originalInfo, aliasInfo) {
		t.Skip("case alias is not the same physical directory")
	}
	canonical, err := store.CanonicalRepoPath(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	aliasCanonical, err := store.CanonicalRepoPath(alias)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DBDir: filepath.Join(t.TempDir(), "db")}
	want, err := repoDBPathsForRepo(cfg, repoRoot, canonical)
	if err != nil {
		t.Fatal(err)
	}
	got, err := repoDBPathsForRepo(cfg, alias, aliasCanonical)
	if err != nil {
		t.Fatal(err)
	}
	if len(want) != 1 || len(got) != 1 || want[0] != got[0] {
		t.Fatalf("case alias selected a different database: canonical=%q alias=%q", want, got)
	}
}

func TestHistoricalAliasDatabaseIsDiscoveredByPhysicalIdentity(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	cfg := config.Config{DBDir: t.TempDir()}
	historical := filepath.Join(cfg.DBDir, store.V2DBFileNameForRepo(alias))
	s, err := store.Open(historical)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertRepo(context.Background(), alias); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	canonical, err := store.CanonicalRepoPath(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := dbPathForRepo(cfg, root, canonical)
	if err != nil {
		t.Fatal(err)
	}
	if got != historical {
		t.Fatalf("historical database = %q, want %q", got, historical)
	}
	app, repo, _, err := openExistingApp(context.Background(), cfg, root)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if repo.RootPath != alias {
		t.Fatalf("historical repository row = %q, want %q", repo.RootPath, alias)
	}
}
