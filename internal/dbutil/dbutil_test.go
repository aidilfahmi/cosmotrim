package dbutil

import (
	"os"
	"path/filepath"
	"testing"

	cmtdb "github.com/cometbft/cometbft-db"
)

func makeDB(t *testing.T, dir, name string) cmtdb.DB {
	t.Helper()
	db, err := cmtdb.NewDB(name, cmtdb.GoLevelDBBackend, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Set([]byte("k"), []byte("v")); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestDrop(t *testing.T) {
	dir := t.TempDir()
	makeDB(t, dir, "tx_index").Close()
	makeDB(t, dir, "state").Close()

	freed, err := Drop("tx_index", GoLevelDB, dir)
	if err != nil || freed <= 0 {
		t.Fatalf("freed=%d err=%v", freed, err)
	}
	if Exists(dir, "tx_index") {
		t.Fatal("tx_index.db still exists")
	}
	if !Exists(dir, "state") {
		t.Fatal("another database was deleted")
	}
}

func TestDropRefusesWhileOpen(t *testing.T) {
	dir := t.TempDir()
	db := makeDB(t, dir, "tx_index") // still open: holds the lock
	defer db.Close()
	if _, err := Drop("tx_index", GoLevelDB, dir); err == nil {
		t.Fatal("expected an error while the database is open")
	}
	if !Exists(dir, "tx_index") {
		t.Fatal("database was deleted although it was open")
	}
}

func TestDropRefusesSymlinkAndMissing(t *testing.T) {
	dir := t.TempDir()
	target := t.TempDir()
	makeDB(t, target, "real").Close()
	if err := os.Symlink(filepath.Join(target, "real.db"), filepath.Join(dir, "tx_index.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := Drop("tx_index", GoLevelDB, dir); err == nil {
		t.Fatal("expected refusal for a symlink")
	}
	if !Exists(target, "real") {
		t.Fatal("symlink target was deleted")
	}
	if _, err := Drop("nope", GoLevelDB, dir); err == nil {
		t.Fatal("expected an error for a missing database")
	}
}
