// Package dbutil opens the node's databases with the same libraries the node
// itself uses: cometbft-db for CometBFT data and cosmos-db for the application.
package dbutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	cmtdb "github.com/cometbft/cometbft-db"
	dbm "github.com/cosmos/cosmos-db"
)

const (
	GoLevelDB = "goleveldb"
	PebbleDB  = "pebbledb"
)

// Exists reports whether <dataDir>/<name>.db is a directory.
func Exists(dataDir, name string) bool {
	st, err := os.Stat(filepath.Join(dataDir, name+".db"))
	return err == nil && st.IsDir()
}

// DetectBackend inspects the files of an existing database to tell goleveldb
// from pebbledb. Pebble writes OPTIONS-* files; goleveldb never does.
func DetectBackend(dataDir string) (string, error) {
	for _, name := range []string{"blockstore", "state", "application", "tx_index"} {
		if !Exists(dataDir, name) {
			continue
		}
		dir := filepath.Join(dataDir, name+".db")
		entries, err := os.ReadDir(dir)
		if err != nil {
			return "", err
		}
		hasCurrent, hasOptions := false, false
		for _, e := range entries {
			switch {
			case e.Name() == "CURRENT":
				hasCurrent = true
			case strings.HasPrefix(e.Name(), "OPTIONS-"):
				hasOptions = true
			}
		}
		if hasOptions {
			return PebbleDB, nil
		}
		if hasCurrent {
			return GoLevelDB, nil
		}
	}
	return "", fmt.Errorf("cannot detect database backend in %s: pass --backend", dataDir)
}

// ValidateBackend accepts only the backends this tool is built and tested for.
func ValidateBackend(b string) error {
	if b != GoLevelDB && b != PebbleDB {
		return fmt.Errorf("unsupported backend %q (want %s or %s)", b, GoLevelDB, PebbleDB)
	}
	return nil
}

func wrapOpenErr(name string, err error) error {
	msg := err.Error()
	if strings.Contains(msg, "resource temporarily unavailable") || strings.Contains(msg, "lock") {
		return fmt.Errorf("open %s.db: %w (is the node still running? stop it first)", name, err)
	}
	return fmt.Errorf("open %s.db: %w", name, err)
}

// OpenComet opens an existing CometBFT database. It never creates one: a wrong
// data dir must fail instead of silently producing empty databases.
func OpenComet(name, backend, dataDir string) (cmtdb.DB, error) {
	if !Exists(dataDir, name) {
		return nil, fmt.Errorf("%s.db not found in %s", name, dataDir)
	}
	db, err := cmtdb.NewDB(name, cmtdb.BackendType(backend), dataDir)
	if err != nil {
		return nil, wrapOpenErr(name, err)
	}
	return db, nil
}

// OpenApp opens an existing application database with cosmos-db.
func OpenApp(name, backend, dataDir string) (dbm.DB, error) {
	if !Exists(dataDir, name) {
		return nil, fmt.Errorf("%s.db not found in %s", name, dataDir)
	}
	db, err := dbm.NewDB(name, dbm.BackendType(backend), dataDir)
	if err != nil {
		return nil, wrapOpenErr(name, err)
	}
	return db, nil
}

// Drop deletes <dataDir>/<name>.db entirely and returns the bytes it freed.
// It first opens the database, which fails if a node still holds its lock, and
// it refuses symlinks, so only a real directory directly inside dataDir is
// ever removed.
func Drop(name, backend, dataDir string) (int64, error) {
	path := filepath.Join(dataDir, name+".db")
	st, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return 0, fmt.Errorf("%s is not a plain directory, refusing to delete", path)
	}
	db, err := OpenComet(name, backend, dataDir)
	if err != nil {
		return 0, err
	}
	if err := db.Close(); err != nil {
		return 0, err
	}
	var size int64
	_ = filepath.WalkDir(path, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, ierr := d.Info(); ierr == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size, os.RemoveAll(path)
}

// CompactComet compacts the whole key range of a CometBFT database.
func CompactComet(db cmtdb.DB) error {
	return db.Compact(nil, nil)
}

// CompactApp compacts the whole key range of an application database.
func CompactApp(db dbm.DB) error {
	switch d := db.(type) {
	case *dbm.GoLevelDB:
		return d.ForceCompact(nil, nil)
	case *dbm.PebbleDB:
		first, last, err := keyRange(db)
		if err != nil || first == nil {
			return err
		}
		return d.DB().Compact(first, append(last, 0xff), true)
	default:
		return errors.New("compaction not supported for this backend")
	}
}

func keyRange(db dbm.DB) (first, last []byte, err error) {
	it, err := db.Iterator(nil, nil)
	if err != nil {
		return nil, nil, err
	}
	if it.Valid() {
		first = append([]byte{}, it.Key()...)
	}
	it.Close()
	rit, err := db.ReverseIterator(nil, nil)
	if err != nil {
		return nil, nil, err
	}
	if rit.Valid() {
		last = append([]byte{}, rit.Key()...)
	}
	rit.Close()
	return first, last, nil
}
