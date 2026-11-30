package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestFindRepoReadOnlyResolvesHistoricalPhysicalAlias(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	dbPath := filepath.Join(t.TempDir(), RepoDatabaseFileName)
	writable, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := writable.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open(sqliteDriverName, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO repos(root_path, canonical_path, created_at, updated_at) VALUES(?, ?, '', '')`, alias, alias); err != nil {
		db.Close()
		t.Fatal(err)
	}
	var historicalRoot, historicalCanonical string
	var id int64
	if err := db.QueryRow(`SELECT id, root_path, canonical_path FROM repos`).Scan(&id, &historicalRoot, &historicalCanonical); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	ro, err := OpenReadOnly(dbPath, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	found, ok, err := ro.FindRepo(t.Context(), root)
	if err != nil || !ok || found.ID != id {
		t.Fatalf("FindRepo = (%+v, %v, %v), want historical row %d", found, ok, err, id)
	}
	if err := ro.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = sql.Open(sqliteDriverName, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var afterRoot, afterCanonical string
	var afterID int64
	if err := db.QueryRow(`SELECT id, root_path, canonical_path FROM repos`).Scan(&afterID, &afterRoot, &afterCanonical); err != nil {
		t.Fatal(err)
	}
	if afterID != id || afterRoot != historicalRoot || afterCanonical != historicalCanonical {
		t.Fatalf("read-only lookup mutated row: before (%d, %q, %q), after (%d, %q, %q)", id, historicalRoot, historicalCanonical, afterID, afterRoot, afterCanonical)
	}

	other := filepath.Join(t.TempDir(), "other")
	if _, err := db.Exec(`INSERT INTO repos(root_path, canonical_path, created_at, updated_at) VALUES(?, ?, '', '')`, other, other); err != nil {
		t.Fatal(err)
	}
	var otherID int64
	if err := db.QueryRow(`SELECT id FROM repos WHERE root_path = ?`, other).Scan(&otherID); err != nil {
		t.Fatal(err)
	}
	if otherID == id {
		t.Fatalf("distinct repository reused ID %d", id)
	}
	db.Close()

	db, err = sql.Open(sqliteDriverName, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	alias2 := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias2); err != nil {
		db.Close()
		t.Skipf("second symlink unavailable: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO repos(root_path, canonical_path, created_at, updated_at) VALUES(?, ?, '', '')`, alias2, alias2); err != nil {
		t.Fatal(err)
	}
	db.Close()
	ro, err = OpenReadOnly(dbPath, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if _, ok, err := ro.FindRepo(t.Context(), root); err == nil || ok {
		t.Fatalf("ambiguous FindRepo = (%v, %v), want refusal", ok, err)
	}
}
