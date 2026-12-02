package database

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// testdata/sqlite-1.39.1-install.tar.gz holds a persistent install (router.db
// and activity.db, fully migrated, with a provider, a client key and one
// Activity row) written by the modernc.org/sqlite v1.39.1 driver (SQLite
// 3.50.4) that shipped before the QuollCall SDK raised the dependency to
// v1.63.0. This opens the old bytes with the current driver, as an in-place
// upgrade does.
func TestPersistentDatabaseOpensAfterSQLiteDriverUpgrade(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f, err := os.Open(filepath.Join("testdata", "sqlite-1.39.1-install.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		out, err := os.OpenFile(filepath.Join(dir, filepath.Base(h.Name)), os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(out, tr); err != nil {
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "router.db")

	for pass := 1; pass <= 2; pass++ { // the second pass reopens what the first wrote
		db, err := Open(context.Background(), path)
		if err != nil {
			t.Fatalf("pass %d: open upgraded database: %v", pass, err)
		}
		if db.FreshInstall {
			t.Fatalf("pass %d: existing install reported as fresh", pass)
		}
		if err := db.Ready(context.Background()); err != nil {
			t.Fatal(err)
		}
		var check string
		if err := db.SQL.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
			t.Fatalf("pass %d: core integrity_check = %q, %v", pass, check, err)
		}
		if db.Activity == nil {
			t.Fatalf("pass %d: Activity database not attached", pass)
		}
		if err := db.Activity.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
			t.Fatalf("pass %d: activity integrity_check = %q, %v", pass, check, err)
		}
		var provider, client, logID string
		if err := db.SQL.QueryRow(`SELECT name FROM providers WHERE id='p1'`).Scan(&provider); err != nil || provider != "provider-a" {
			t.Fatalf("pass %d: provider = %q, %v", pass, provider, err)
		}
		if err := db.SQL.QueryRow(`SELECT name FROM client_keys WHERE id='ck1'`).Scan(&client); err != nil || client != "fixture-client" {
			t.Fatalf("pass %d: client key = %q, %v", pass, client, err)
		}
		if err := db.Activity.QueryRow(`SELECT id FROM request_logs WHERE id='log1'`).Scan(&logID); err != nil || logID != "log1" {
			t.Fatalf("pass %d: activity row = %q, %v", pass, logID, err)
		}
		var violations int
		if err := db.SQL.QueryRow(`SELECT count(*) FROM pragma_foreign_key_check`).Scan(&violations); err != nil || violations != 0 {
			t.Fatalf("pass %d: foreign_key_check violations = %d, %v", pass, violations, err)
		}
		// The upgraded files stay writable.
		if _, err := db.SQL.Exec(`INSERT INTO namespaces(name,kind,entity_id) VALUES(?,?,?)`, "written-pass-"+string(rune('0'+pass)), "real", "p-new-"+string(rune('0'+pass))); err != nil {
			t.Fatalf("pass %d: write after upgrade: %v", pass, err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
